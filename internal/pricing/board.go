package pricing

import (
	"sync"
	"time"
)

// Amount represents a monetary value in cents (分).
type Amount int64

// BoardEntry holds the current and previous price for a SKU.
type BoardEntry struct {
	SKU       string
	Price     Amount
	PrevPrice Amount
	UpdatedAt time.Time
}

// PriceBoard tracks live gold prices per SKU and computes volatility.
type PriceBoard struct {
	mu     sync.RWMutex
	prices map[string]BoardEntry
}

// NewPriceBoard creates an empty price board.
func NewPriceBoard() *PriceBoard {
	return &PriceBoard{prices: make(map[string]BoardEntry)}
}

// SetPrice updates the price for a SKU and returns the absolute change in basis points.
func (b *PriceBoard) SetPrice(sku string, price Amount, now time.Time) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	prev := Amount(0)
	if e, ok := b.prices[sku]; ok {
		prev = e.Price
	}
	b.prices[sku] = BoardEntry{
		SKU:       sku,
		Price:     price,
		PrevPrice: prev,
		UpdatedAt: now,
	}
	return BPSChange(prev, price)
}

// GetPrice returns the current price for a SKU.
func (b *PriceBoard) GetPrice(sku string) (Amount, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	e, ok := b.prices[sku]
	if !ok {
		return 0, false
	}
	return e.Price, true
}

// Snapshot returns a copy of all board entries.
func (b *PriceBoard) Snapshot() []BoardEntry {
	b.mu.RLock()
	defer b.mu.RUnlock()
	result := make([]BoardEntry, 0, len(b.prices))
	for _, e := range b.prices {
		result = append(result, e)
	}
	return result
}

// BPSChange returns the absolute percentage change from old to new in basis points.
func BPSChange(old, new Amount) int {
	if old == 0 {
		return 0
	}
	diff := int64(new) - int64(old)
	bps := diff * 10000 / int64(old)
	if bps < 0 {
		bps = -bps
	}
	return int(bps)
}
