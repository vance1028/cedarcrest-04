package quota

import (
	"errors"
	"sync"
	"time"
)

// Tier represents a customer loyalty tier that affects quota allocation.
type Tier string

const (
	TierStandard Tier = "standard"
	TierGold     Tier = "gold"
	TierVIP      Tier = "vip"
)

// ReservationStatus tracks a bank-channel reservation lifecycle.
type ReservationStatus string

const (
	StatusAllocated  ReservationStatus = "allocated"
	StatusWaitlisted ReservationStatus = "waitlisted"
	StatusReleased   ReservationStatus = "released"
)

// ProductQuota holds the daily quota for a product and tier.
type ProductQuota struct {
	Product    string
	Tier       Tier
	DailyLimit int64
	Remaining  int64
	UpdatedAt  time.Time
}

// Reservation is a bank-channel reservation for gold bars or coins.
type Reservation struct {
	ID         string
	Product    string
	CustomerID string
	Tier       Tier
	Quantity   int64
	Status     ReservationStatus
	CreatedAt  time.Time
}

// Manager handles quota allocation, waitlisting, and daily reset.
type Manager struct {
	mu       sync.Mutex
	quotas   map[string]*ProductQuota
	reserve  map[string]*Reservation
	waitlist []*Reservation
}

// NewManager creates a quota manager.
func NewManager() *Manager {
	return &Manager{
		quotas:  make(map[string]*ProductQuota),
		reserve: make(map[string]*Reservation),
	}
}

func quotaKey(product string, tier Tier) string {
	return product + "|" + string(tier)
}

// SetDailyLimit configures the daily quota for a product and tier.
func (m *Manager) SetDailyLimit(product string, tier Tier, limit int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := quotaKey(product, tier)
	if q, ok := m.quotas[k]; ok {
		q.DailyLimit = limit
		if q.Remaining > limit {
			q.Remaining = limit
		}
		q.UpdatedAt = time.Now()
		return
	}
	m.quotas[k] = &ProductQuota{
		Product:    product,
		Tier:       tier,
		DailyLimit: limit,
		Remaining:  limit,
		UpdatedAt:  time.Now(),
	}
}

// Reserve attempts to allocate quota. If insufficient, the request is waitlisted.
func (m *Manager) Reserve(id, product, customerID string, tier Tier, qty int64) (*Reservation, error) {
	if qty <= 0 {
		return nil, ErrInvalidQuantity
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := quotaKey(product, tier)
	q, ok := m.quotas[k]
	if !ok {
		return nil, ErrQuotaNotConfigured
	}
	r := &Reservation{
		ID:         id,
		Product:    product,
		CustomerID: customerID,
		Tier:       tier,
		Quantity:   qty,
		CreatedAt:  time.Now(),
	}
	if q.Remaining >= qty {
		q.Remaining -= qty
		q.UpdatedAt = time.Now()
		r.Status = StatusAllocated
	} else {
		r.Status = StatusWaitlisted
		m.waitlist = append(m.waitlist, r)
	}
	m.reserve[id] = r
	return r, nil
}

// Release returns allocated quota to the pool and backfills the waitlist in FIFO order.
func (m *Manager) Release(id string) (*Reservation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.reserve[id]
	if !ok {
		return nil, ErrReservationNotFound
	}
	if r.Status == StatusReleased {
		return nil, ErrAlreadyReleased
	}
	if r.Status == StatusAllocated {
		k := quotaKey(r.Product, r.Tier)
		if q, ok := m.quotas[k]; ok {
			q.Remaining += r.Quantity
			q.UpdatedAt = time.Now()
		}
	}
	r.Status = StatusReleased
	m.backfill()
	return r, nil
}

// backfill allocates returned quota to waitlisted reservations.
// Caller must hold m.mu.
func (m *Manager) backfill() int {
	filled := 0
	i := 0
	for i < len(m.waitlist) {
		r := m.waitlist[i]
		if r.Status != StatusWaitlisted {
			m.waitlist = append(m.waitlist[:i], m.waitlist[i+1:]...)
			continue
		}
		k := quotaKey(r.Product, r.Tier)
		q, ok := m.quotas[k]
		if !ok {
			i++
			continue
		}
		if q.Remaining >= r.Quantity {
			q.Remaining -= r.Quantity
			q.UpdatedAt = time.Now()
			r.Status = StatusAllocated
			m.waitlist = append(m.waitlist[:i], m.waitlist[i+1:]...)
			filled++
		} else {
			i++
		}
	}
	return filled
}

// ResetDaily restores all quotas to their daily limits.
func (m *Manager) ResetDaily() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, q := range m.quotas {
		q.Remaining = q.DailyLimit
		q.UpdatedAt = time.Now()
	}
	m.backfill()
}

// GetQuota returns a copy of the current quota for a product and tier.
func (m *Manager) GetQuota(product string, tier Tier) (*ProductQuota, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := quotaKey(product, tier)
	q, ok := m.quotas[k]
	if !ok {
		return nil, false
	}
	cp := *q
	return &cp, true
}

// GetReservation returns a copy of a reservation by ID.
func (m *Manager) GetReservation(id string) (*Reservation, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.reserve[id]
	if !ok {
		return nil, false
	}
	cp := *r
	return &cp, true
}

// WaitlistLength returns the number of currently waitlisted reservations.
func (m *Manager) WaitlistLength() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, r := range m.waitlist {
		if r.Status == StatusWaitlisted {
			count++
		}
	}
	return count
}

var (
	ErrQuotaNotConfigured  = errors.New("quota: not configured for product+tier")
	ErrReservationNotFound = errors.New("quota: reservation not found")
	ErrAlreadyReleased     = errors.New("quota: already released")
	ErrInvalidQuantity     = errors.New("quota: invalid quantity")
)
