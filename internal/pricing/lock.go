package pricing

import (
	"errors"
	"sync"
	"time"
)

// LockStatus represents the lifecycle state of a price lock.
type LockStatus string

const (
	LockActive      LockStatus = "active"
	LockExpired     LockStatus = "expired"
	LockInvalidated LockStatus = "invalidated"
	LockUsed        LockStatus = "used"
)

// PriceLock is a short-lived guarantee of a gold price for a SKU.
type PriceLock struct {
	ID        string
	SKU       string
	Price     Amount
	CreatedAt time.Time
	ExpiresAt time.Time
	Status    LockStatus
}

// LockManager creates and validates price locks with TTL and volatility checks.
type LockManager struct {
	mu            sync.Mutex
	locks         map[string]*PriceLock
	board         *PriceBoard
	volatilityBPS int
	window        time.Duration
}

// NewLockManager creates a lock manager backed by the given price board.
func NewLockManager(board *PriceBoard, volatilityBPS int, window time.Duration) *LockManager {
	return &LockManager{
		locks:         make(map[string]*PriceLock),
		board:         board,
		volatilityBPS: volatilityBPS,
		window:        window,
	}
}

// CreateLock creates a new active price lock for the given SKU at the board price.
func (m *LockManager) CreateLock(id, sku string, now time.Time) (*PriceLock, error) {
	price, ok := m.board.GetPrice(sku)
	if !ok {
		return nil, ErrUnknownSKU
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	lock := &PriceLock{
		ID:        id,
		SKU:       sku,
		Price:     price,
		CreatedAt: now,
		ExpiresAt: now.Add(m.window),
		Status:    LockActive,
	}
	m.locks[id] = lock
	cp := *lock
	return &cp, nil
}

// Validate checks whether a lock is still usable at the given time.
// It transitions the lock to expired or invalidated when conditions are met.
func (m *LockManager) Validate(id string, now time.Time) (*PriceLock, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lock, ok := m.locks[id]
	if !ok {
		return nil, ErrLockNotFound
	}
	switch lock.Status {
	case LockUsed:
		return nil, ErrLockUsed
	case LockExpired:
		return nil, ErrLockExpired
	case LockInvalidated:
		return nil, ErrLockInvalidated
	}
	if !now.Before(lock.ExpiresAt) {
		lock.Status = LockExpired
		return nil, ErrLockExpired
	}
	current, ok := m.board.GetPrice(lock.SKU)
	if !ok {
		lock.Status = LockInvalidated
		return nil, ErrLockInvalidated
	}
	if BPSChange(lock.Price, current) > m.volatilityBPS {
		lock.Status = LockInvalidated
		return nil, ErrLockInvalidated
	}
	cp := *lock
	return &cp, nil
}

// MarkUsed transitions a lock to the used state after settlement.
func (m *LockManager) MarkUsed(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	lock, ok := m.locks[id]
	if !ok {
		return ErrLockNotFound
	}
	lock.Status = LockUsed
	return nil
}

// SweepExpired transitions all timed-out active locks to expired and returns the count.
func (m *LockManager) SweepExpired(now time.Time) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, lock := range m.locks {
		if lock.Status == LockActive && !now.Before(lock.ExpiresAt) {
			lock.Status = LockExpired
			count++
		}
	}
	return count
}

// Get returns a copy of a lock by ID.
func (m *LockManager) Get(id string) (*PriceLock, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lock, ok := m.locks[id]
	if !ok {
		return nil, false
	}
	cp := *lock
	return &cp, true
}

var (
	ErrUnknownSKU      = errors.New("pricing: unknown sku")
	ErrLockNotFound    = errors.New("pricing: lock not found")
	ErrLockExpired     = errors.New("pricing: lock expired")
	ErrLockInvalidated = errors.New("pricing: lock invalidated by volatility")
	ErrLockUsed        = errors.New("pricing: lock already used")
)
