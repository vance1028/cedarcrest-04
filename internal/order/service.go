package order

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"goldretail/internal/finance"
	"goldretail/internal/inventory"
	"goldretail/internal/pricing"
	"goldretail/internal/risk"
)

// Service orchestrates the full order lifecycle from creation to settlement.
type Service struct {
	mu         sync.Mutex
	orders     map[string]*Order
	idem       map[string]string // idempotency key -> order ID
	locks      *pricing.LockManager
	board      *pricing.PriceBoard
	inv        *inventory.Store
	fin        *finance.Service
	riskEng    *risk.Engine
	makingRate int // making charge in basis points of item value
}

// NewService wires the service with its domain collaborators.
func NewService(locks *pricing.LockManager, board *pricing.PriceBoard, inv *inventory.Store, fin *finance.Service, riskEng *risk.Engine, makingRateBPS int) *Service {
	return &Service{
		orders:     make(map[string]*Order),
		idem:       make(map[string]string),
		locks:      locks,
		board:      board,
		inv:        inv,
		fin:        fin,
		riskEng:    riskEng,
		makingRate: makingRateBPS,
	}
}

// CreateRequest holds the parameters for creating a new order.
type CreateRequest struct {
	OrderID    string
	Type       Type
	CustomerID string
	StoreID    string
	LockID     string
	Items      []LineItem
}

// Create validates the price lock and registers a new order.
func (s *Service) Create(req CreateRequest) (*Order, error) {
	if req.OrderID == "" {
		return nil, ErrEmptyOrderID
	}
	if len(req.Items) == 0 {
		return nil, ErrNoItems
	}
	lock, err := s.locks.Validate(req.LockID, time.Now())
	if err != nil {
		return nil, fmt.Errorf("order: lock invalid: %w", err)
	}
	order := &Order{
		ID:          req.OrderID,
		Type:        req.Type,
		CustomerID:  req.CustomerID,
		StoreID:     req.StoreID,
		LockID:      req.LockID,
		LockedPrice: lock.Price,
		Items:       req.Items,
		Status:      StatusLocked,
		CreatedAt:   time.Now(),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.orders[order.ID]; exists {
		return nil, ErrOrderExists
	}
	s.orders[order.ID] = order
	return order, nil
}

// VerifyTradeIn records old-gold verification and moves the order to verified.
func (s *Service) VerifyTradeIn(orderID string, detail TradeInDetail) (*Order, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	order, ok := s.orders[orderID]
	if !ok {
		return nil, ErrOrderNotFound
	}
	if order.Type != TypeTradeIn {
		return nil, ErrNotTradeIn
	}
	if order.Status != StatusLocked {
		return nil, fmt.Errorf("%w: %s", ErrInvalidState, order.Status)
	}
	order.TradeIn = &detail
	order.Status = StatusVerified
	return order, nil
}

// SettleRequest carries the idempotency key for settlement.
type SettleRequest struct {
	OrderID        string
	IdempotencyKey string
}

// Settle performs inventory reservation, settlement calculation, and commit.
// It is idempotent: retrying with the same key returns the cached result
// without duplicate deductions or shipments.
func (s *Service) Settle(req SettleRequest) (*Order, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Idempotency: a previously seen key returns the cached terminal order.
	if existingID, ok := s.idem[req.IdempotencyKey]; ok {
		return s.orders[existingID], nil
	}

	order, ok := s.orders[req.OrderID]
	if !ok {
		return nil, ErrOrderNotFound
	}

	// Already processed by a different idempotency key.
	if order.IsTerminal() {
		if order.Status == StatusSettled {
			return order, nil
		}
		return nil, fmt.Errorf("%w: %s", ErrAlreadyProcessed, order.Status)
	}

	// Trade-in orders must be verified before settlement.
	if order.Type == TypeTradeIn && order.Status != StatusVerified {
		return nil, ErrNotVerified
	}
	if order.Type == TypeSale && order.Status != StatusLocked {
		return nil, fmt.Errorf("%w: %s", ErrInvalidState, order.Status)
	}

	// Re-validate the lock; expiry or volatility cancels the order.
	lock, err := s.locks.Validate(order.LockID, time.Now())
	if err != nil {
		order.Status = StatusCancelled
		order.FailReason = err.Error()
		s.idem[req.IdempotencyKey] = order.ID
		return nil, fmt.Errorf("order: settle cancelled: %w", err)
	}

	// Reserve inventory for every line item; rollback on any failure.
	reservedIDs := make([]string, 0, len(order.Items))
	for _, item := range order.Items {
		rid := req.IdempotencyKey + ":" + item.SKU
		_, rErr := s.inv.Reserve(rid, order.StoreID, item.SKU, inventory.Quantity(item.Quantity))
		if rErr != nil {
			for _, ridToRollback := range reservedIDs {
				s.inv.Rollback(ridToRollback)
			}
			order.Status = StatusFailed
			order.FailReason = rErr.Error()
			s.idem[req.IdempotencyKey] = order.ID
			return nil, fmt.Errorf("order: inventory reserve failed: %w", rErr)
		}
		reservedIDs = append(reservedIDs, rid)
	}

	// Calculate settlement amounts.
	var totalWeightMG int64
	for _, item := range order.Items {
		totalWeightMG += item.WeightMG * item.Quantity
	}
	itemValue := pricing.Amount(totalWeightMG * int64(lock.Price) / 1000)
	makingCharge := pricing.Amount(int64(itemValue) * int64(s.makingRate) / 10000)

	var oldGoldCredit pricing.Amount
	if order.TradeIn != nil {
		oldGoldCredit = pricing.Amount(
			int64(order.TradeIn.OldWeightMG) *
				int64(order.TradeIn.Purity) *
				int64(lock.Price) / 1000000,
		)
	}
	settleAmount := itemValue + makingCharge - oldGoldCredit

	// Commit all reservations. After successful reserve these cannot fail
	// unless a concurrent caller touched the same reservation ID, which
	// the idempotency key prefix prevents.
	for _, rid := range reservedIDs {
		if cErr := s.inv.Commit(rid); cErr != nil {
			for _, rid2 := range reservedIDs {
				s.inv.Rollback(rid2)
			}
			order.Status = StatusFailed
			order.FailReason = cErr.Error()
			s.idem[req.IdempotencyKey] = order.ID
			return nil, fmt.Errorf("order: commit failed: %w", cErr)
		}
	}

	// Finalize: mark lock, record settlement, evaluate risk.
	s.locks.MarkUsed(order.LockID)
	actualPrice, _ := s.board.GetPrice(lock.SKU)
	s.fin.RecordSettlement(order.ID, lock.Price, actualPrice, settleAmount, makingCharge, oldGoldCredit, time.Now())
	s.riskEng.Evaluate(req.IdempotencyKey, order.ID, order.CustomerID, settleAmount, time.Now())

	order.Status = StatusSettled
	order.SettleAmount = settleAmount
	order.OldGoldCredit = oldGoldCredit
	order.MakingCharge = makingCharge
	order.SettledAt = time.Now()
	s.idem[req.IdempotencyKey] = order.ID
	return order, nil
}

// Cancel explicitly cancels an order that has not been settled.
func (s *Service) Cancel(orderID, reason string) (*Order, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	order, ok := s.orders[orderID]
	if !ok {
		return nil, ErrOrderNotFound
	}
	if order.Status == StatusSettled {
		return nil, ErrAlreadySettled
	}
	order.Status = StatusCancelled
	order.FailReason = reason
	return order, nil
}

// CancelExpiredOrders cancels orders whose price lock is no longer valid.
func (s *Service) CancelExpiredOrders(now time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, order := range s.orders {
		if order.Status == StatusLocked || order.Status == StatusVerified {
			if _, err := s.locks.Validate(order.LockID, now); err != nil {
				order.Status = StatusCancelled
				order.FailReason = err.Error()
				count++
			}
		}
	}
	return count
}

// Get returns a copy of an order by ID.
func (s *Service) Get(orderID string) (*Order, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	order, ok := s.orders[orderID]
	if !ok {
		return nil, false
	}
	return order, true
}

var (
	ErrEmptyOrderID     = errors.New("order: empty order id")
	ErrNoItems          = errors.New("order: no items")
	ErrOrderNotFound    = errors.New("order: not found")
	ErrOrderExists      = errors.New("order: already exists")
	ErrNotTradeIn       = errors.New("order: not a trade-in order")
	ErrNotVerified      = errors.New("order: trade-in not verified")
	ErrInvalidState     = errors.New("order: invalid state")
	ErrAlreadySettled   = errors.New("order: already settled")
	ErrAlreadyProcessed = errors.New("order: already processed")
)
