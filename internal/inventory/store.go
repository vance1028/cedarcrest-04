package inventory

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// Quantity represents a count of physical items in stock.
type Quantity int64

// ReservationStatus tracks the lifecycle of an inventory hold.
type ReservationStatus string

const (
	ReservationActive     ReservationStatus = "active"
	ReservationCommitted  ReservationStatus = "committed"
	ReservationRolledBack ReservationStatus = "rolled_back"
)

// Item holds stock levels for a SKU at a store.
type Item struct {
	SKU       string
	StoreID   string
	Available Quantity
	Reserved  Quantity
	Threshold Quantity
	UpdatedAt time.Time
}

// Reservation tracks a reserved quantity pending commit or rollback.
type Reservation struct {
	ID        string
	SKU       string
	StoreID   string
	Quantity  Quantity
	Status    ReservationStatus
	CreatedAt time.Time
}

// RestockSuggestion is generated when stock falls at or below threshold.
type RestockSuggestion struct {
	SKU       string
	StoreID   string
	Current   Quantity
	Threshold Quantity
	Suggested Quantity
	Reason    string
}

// Store manages inventory with serialized per-SKU deduction to prevent overselling.
type Store struct {
	mu       sync.Mutex
	items    map[string]*Item
	reserve  map[string]*Reservation
	suggests []RestockSuggestion
}

// NewStore creates an inventory store.
func NewStore() *Store {
	return &Store{
		items:   make(map[string]*Item),
		reserve: make(map[string]*Reservation),
	}
}

func itemKey(storeID, sku string) string {
	return storeID + "|" + sku
}

// AddStock sets or replenishes available stock for a SKU at a store.
func (s *Store) AddStock(storeID, sku string, qty, threshold Quantity) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := itemKey(storeID, sku)
	if item, ok := s.items[k]; ok {
		item.Available += qty
		item.Threshold = threshold
		item.UpdatedAt = time.Now()
		return
	}
	s.items[k] = &Item{
		SKU:       sku,
		StoreID:   storeID,
		Available: qty,
		Threshold: threshold,
		UpdatedAt: time.Now(),
	}
}

// Reserve atomically reserves quantity for a SKU at a store.
// Concurrent calls for the same batch are serialized to prevent overselling.
func (s *Store) Reserve(id, storeID, sku string, qty Quantity) (*Reservation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := itemKey(storeID, sku)
	item, ok := s.items[k]
	if !ok {
		return nil, fmt.Errorf("%w: %s/%s", ErrItemNotFound, storeID, sku)
	}
	if item.Available < qty {
		return nil, fmt.Errorf("%w: have %d need %d", ErrInsufficientStock, item.Available, qty)
	}
	item.Available -= qty
	item.Reserved += qty
	item.UpdatedAt = time.Now()
	r := &Reservation{
		ID:        id,
		SKU:       sku,
		StoreID:   storeID,
		Quantity:  qty,
		Status:    ReservationActive,
		CreatedAt: time.Now(),
	}
	s.reserve[id] = r
	return r, nil
}

// Commit finalizes a reservation, permanently removing stock from reserved.
func (s *Store) Commit(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.reserve[id]
	if !ok {
		return ErrReservationNotFound
	}
	if r.Status != ReservationActive {
		return fmt.Errorf("%w: %s", ErrReservationNotActive, r.Status)
	}
	k := itemKey(r.StoreID, r.SKU)
	item, ok := s.items[k]
	if !ok {
		return ErrItemNotFound
	}
	item.Reserved -= r.Quantity
	item.UpdatedAt = time.Now()
	r.Status = ReservationCommitted
	return nil
}

// Rollback returns reserved stock to available.
func (s *Store) Rollback(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.reserve[id]
	if !ok {
		return ErrReservationNotFound
	}
	if r.Status != ReservationActive {
		return fmt.Errorf("%w: %s", ErrReservationNotActive, r.Status)
	}
	k := itemKey(r.StoreID, r.SKU)
	item, ok := s.items[k]
	if !ok {
		return ErrItemNotFound
	}
	item.Reserved -= r.Quantity
	item.Available += r.Quantity
	item.UpdatedAt = time.Now()
	r.Status = ReservationRolledBack
	return nil
}

// Transfer moves available stock from one store to another atomically.
func (s *Store) Transfer(transferID, fromStore, toStore, sku string, qty Quantity) error {
	if fromStore == toStore {
		return ErrSameStore
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	fromKey := itemKey(fromStore, sku)
	toKey := itemKey(toStore, sku)
	from, ok := s.items[fromKey]
	if !ok {
		return fmt.Errorf("%w: source %s/%s", ErrItemNotFound, fromStore, sku)
	}
	if from.Available < qty {
		return fmt.Errorf("%w: source has %d need %d", ErrInsufficientStock, from.Available, qty)
	}
	from.Available -= qty
	from.UpdatedAt = time.Now()
	to, ok := s.items[toKey]
	if !ok {
		s.items[toKey] = &Item{
			SKU:       sku,
			StoreID:   toStore,
			Available: qty,
			UpdatedAt: time.Now(),
		}
	} else {
		to.Available += qty
		to.UpdatedAt = time.Now()
	}
	return nil
}

// Get returns a copy of the current stock levels for a SKU at a store.
func (s *Store) Get(storeID, sku string) (*Item, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := itemKey(storeID, sku)
	item, ok := s.items[k]
	if !ok {
		return nil, false
	}
	cp := *item
	return &cp, true
}

// SuggestRestock scans all items and records suggestions for those at or below threshold.
func (s *Store) SuggestRestock() []RestockSuggestion {
	s.mu.Lock()
	defer s.mu.Unlock()
	var suggestions []RestockSuggestion
	for _, item := range s.items {
		if item.Available <= item.Threshold {
			suggested := item.Threshold*2 - item.Available
			if suggested < item.Threshold {
				suggested = item.Threshold
			}
			sug := RestockSuggestion{
				SKU:       item.SKU,
				StoreID:   item.StoreID,
				Current:   item.Available,
				Threshold: item.Threshold,
				Suggested: suggested,
				Reason:    "below_threshold",
			}
			suggestions = append(suggestions, sug)
		}
	}
	s.suggests = suggestions
	return suggestions
}

// PendingSuggestions returns the last computed restock suggestions.
func (s *Store) PendingSuggestions() []RestockSuggestion {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]RestockSuggestion(nil), s.suggests...)
}

var (
	ErrInsufficientStock    = errors.New("inventory: insufficient stock")
	ErrReservationNotFound  = errors.New("inventory: reservation not found")
	ErrReservationNotActive = errors.New("inventory: reservation not active")
	ErrItemNotFound         = errors.New("inventory: item not found")
	ErrSameStore            = errors.New("inventory: source and destination are the same store")
)
