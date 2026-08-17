package finance

import (
	"sync"
	"time"

	"goldretail/internal/pricing"
)

// Settlement records the financial outcome of a settled order.
type Settlement struct {
	OrderID       string
	LockedPrice   pricing.Amount
	ActualPrice   pricing.Amount
	PriceDiff     pricing.Amount
	SettleAmount  pricing.Amount
	MakingCharge  pricing.Amount
	OldGoldCredit pricing.Amount
	CreatedAt     time.Time
}

// ReconEntry is a reconciliation entry comparing locked vs actual prices.
type ReconEntry struct {
	OrderID      string
	SettleAmount pricing.Amount
	PriceDiff    pricing.Amount
	BPS          int
	Status       string
}

// Service records settlements and produces reconciliation reports.
type Service struct {
	mu          sync.Mutex
	settlements map[string]*Settlement
}

// NewService creates a finance service.
func NewService() *Service {
	return &Service{settlements: make(map[string]*Settlement)}
}

// RecordSettlement creates or overwrites a settlement record.
func (s *Service) RecordSettlement(orderID string, lockedPrice, actualPrice, settleAmount, makingCharge, oldGoldCredit pricing.Amount, now time.Time) *Settlement {
	s.mu.Lock()
	defer s.mu.Unlock()
	stl := &Settlement{
		OrderID:       orderID,
		LockedPrice:   lockedPrice,
		ActualPrice:   actualPrice,
		PriceDiff:     actualPrice - lockedPrice,
		SettleAmount:  settleAmount,
		MakingCharge:  makingCharge,
		OldGoldCredit: oldGoldCredit,
		CreatedAt:     now,
	}
	s.settlements[orderID] = stl
	return stl
}

// GetSettlement returns a copy of a settlement by order ID.
func (s *Service) GetSettlement(orderID string) (*Settlement, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stl, ok := s.settlements[orderID]
	if !ok {
		return nil, false
	}
	cp := *stl
	return &cp, true
}

// Reconcile produces a reconciliation report flagging price variances
// that exceed the given threshold in basis points.
func (s *Service) Reconcile(varianceThresholdBPS int) []ReconEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := make([]ReconEntry, 0, len(s.settlements))
	for _, stl := range s.settlements {
		bps := 0
		status := "matched"
		if stl.LockedPrice != 0 {
			diff := int64(stl.PriceDiff)
			bps = int(diff * 10000 / int64(stl.LockedPrice))
			if bps < 0 {
				bps = -bps
			}
			if bps > varianceThresholdBPS {
				status = "variance"
			}
		}
		entries = append(entries, ReconEntry{
			OrderID:      stl.OrderID,
			SettleAmount: stl.SettleAmount,
			PriceDiff:    stl.PriceDiff,
			BPS:          bps,
			Status:       status,
		})
	}
	return entries
}

// SettlementCount returns the number of recorded settlements.
func (s *Service) SettlementCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.settlements)
}
