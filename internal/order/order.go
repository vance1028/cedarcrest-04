package order

import (
	"time"

	"goldretail/internal/pricing"
)

// Type distinguishes sale from trade-in transactions.
type Type string

const (
	TypeSale    Type = "sale"
	TypeTradeIn Type = "trade_in"
)

// Status is the lifecycle state of an order.
type Status string

const (
	StatusLocked    Status = "locked"
	StatusVerified  Status = "verified"
	StatusSettled   Status = "settled"
	StatusCancelled Status = "cancelled"
	StatusFailed    Status = "failed"
)

// LineItem represents a new item being purchased.
type LineItem struct {
	SKU      string
	Quantity int64
	WeightMG int64 // weight per piece in milligrams
}

// TradeInDetail holds old-gold verification data for a trade-in order.
type TradeInDetail struct {
	OldWeightMG int64 // milligrams of old gold
	Purity      int   // purity in per-mille (e.g. 999 = 99.9%)
}

// Order is the core aggregate for a gold retail transaction.
type Order struct {
	ID            string
	Type          Type
	CustomerID    string
	StoreID       string
	LockID        string
	LockedPrice   pricing.Amount
	Items         []LineItem
	TradeIn       *TradeInDetail
	Status        Status
	SettleAmount  pricing.Amount
	OldGoldCredit pricing.Amount
	MakingCharge  pricing.Amount
	CreatedAt     time.Time
	SettledAt     time.Time
	FailReason    string
}

// IsTerminal reports whether the order is in a final state.
func (o *Order) IsTerminal() bool {
	return o.Status == StatusSettled || o.Status == StatusCancelled || o.Status == StatusFailed
}
