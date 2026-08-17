package order

import (
	"testing"
	"time"
)

func TestSettlementUsesQuantityForTotalWeight(t *testing.T) {
	svc, _, locks, inv := newTestService(t, 5*time.Minute)
	now := time.Date(2026, 8, 17, 10, 0, 0, 0, time.UTC)
	if _, err := locks.CreateLock("quantity-lock", "GOLD999", now); err != nil {
		t.Fatalf("lock: %v", err)
	}
	inv.AddStock("store-1", "RING-MULTI", 2, 0)
	_, err := svc.Create(CreateRequest{OrderID: "quantity-order", Type: TypeSale, CustomerID: "customer", StoreID: "store-1", LockID: "quantity-lock", Items: []LineItem{{SKU: "RING-MULTI", Quantity: 2, WeightMG: 5000}}})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	got, err := svc.Settle(SettleRequest{OrderID: "quantity-order", IdempotencyKey: "quantity-key"})
	if err != nil {
		t.Fatalf("settle: %v", err)
	}
	if got.SettleAmount != 862500 {
		t.Fatalf("settlement amount = %d, want 862500", got.SettleAmount)
	}
}
