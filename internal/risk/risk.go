package risk

import (
	"sync"
	"time"

	"goldretail/internal/pricing"
)

// Severity rates the risk level of a flagged transaction.
type Severity string

const (
	SeverityLow    Severity = "low"
	SeverityMedium Severity = "medium"
	SeverityHigh   Severity = "high"
)

// Flag is a risk flag raised on a transaction.
type Flag struct {
	ID         string
	OrderID    string
	CustomerID string
	Reason     string
	Severity   Severity
	Amount     pricing.Amount
	CreatedAt  time.Time
}

// Config holds thresholds for risk evaluation.
type Config struct {
	LargeAmountThreshold pricing.Amount
	FrequentCount        int
	FrequentWindow       time.Duration
}

// Engine evaluates settled transactions and flags suspicious activity.
type Engine struct {
	mu      sync.Mutex
	flags   []*Flag
	history map[string][]time.Time
	cfg     Config
}

// NewEngine creates a risk engine with the given configuration.
func NewEngine(cfg Config) *Engine {
	return &Engine{
		history: make(map[string][]time.Time),
		cfg:     cfg,
	}
}

// Evaluate checks a settled transaction and returns any flags raised.
func (e *Engine) Evaluate(flagPrefix, orderID, customerID string, amount pricing.Amount, now time.Time) []Flag {
	e.mu.Lock()
	defer e.mu.Unlock()
	var raised []Flag

	if amount >= e.cfg.LargeAmountThreshold {
		f := Flag{
			ID:         flagPrefix + ":large",
			OrderID:    orderID,
			CustomerID: customerID,
			Reason:     "large_single_transaction",
			Severity:   SeverityHigh,
			Amount:     amount,
			CreatedAt:  now,
		}
		e.flags = append(e.flags, &f)
		raised = append(raised, f)
	}

	e.history[customerID] = append(e.history[customerID], now)
	cutoff := now.Add(-e.cfg.FrequentWindow)
	var recent []time.Time
	for _, t := range e.history[customerID] {
		if t.After(cutoff) {
			recent = append(recent, t)
		}
	}
	e.history[customerID] = recent
	if len(recent) >= e.cfg.FrequentCount {
		f := Flag{
			ID:         flagPrefix + ":frequent",
			OrderID:    orderID,
			CustomerID: customerID,
			Reason:     "frequent_transaction",
			Severity:   SeverityMedium,
			Amount:     amount,
			CreatedAt:  now,
		}
		e.flags = append(e.flags, &f)
		raised = append(raised, f)
	}
	return raised
}

// Flags returns copies of all risk flags.
func (e *Engine) Flags() []Flag {
	e.mu.Lock()
	defer e.mu.Unlock()
	result := make([]Flag, len(e.flags))
	for i, f := range e.flags {
		result[i] = *f
	}
	return result
}
