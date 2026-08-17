package order

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"goldretail/internal/finance"
	"goldretail/internal/inventory"
	"goldretail/internal/pricing"
	"goldretail/internal/risk"
)

func newTestService(t *testing.T, window time.Duration) (*Service, *pricing.PriceBoard, *pricing.LockManager, *inventory.Store) {
	t.Helper()
	board := pricing.NewPriceBoard()
	board.SetPrice("GOLD999", 75000, time.Now()) // ¥750.00/g
	locks := pricing.NewLockManager(board, 200, window)
	inv := inventory.NewStore()
	fin := finance.NewService()
	riskEng := risk.NewEngine(risk.Config{
		LargeAmountThreshold: 100000000,
		FrequentCount:        99,
		FrequentWindow:       time.Minute,
	})
	svc := NewService(locks, board, inv, fin, riskEng, 1500) // 15% making
	return svc, board, locks, inv
}

func TestCreateOrder_Success(t *testing.T) {
	svc, _, locks, _ := newTestService(t, 5*time.Minute)
	locks.CreateLock("lck-create", "GOLD999", time.Now())

	ord, err := svc.Create(CreateRequest{
		OrderID: "ord-1", Type: TypeSale,
		CustomerID: "cust-1", StoreID: "store-1", LockID: "lck-create",
		Items: []LineItem{{SKU: "NECKLACE-A", Quantity: 1, WeightMG: 5000}},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if ord.Status != StatusLocked {
		t.Errorf("expected locked, got %s", ord.Status)
	}
	if ord.LockedPrice != 75000 {
		t.Errorf("expected locked price 75000, got %d", ord.LockedPrice)
	}
}

func TestSettle_TradeIn_Success(t *testing.T) {
	svc, _, locks, inv := newTestService(t, 5*time.Minute)
	locks.CreateLock("lck-trade", "GOLD999", time.Now())
	inv.AddStock("store-1", "NECKLACE-A", 5, 1)

	svc.Create(CreateRequest{
		OrderID: "ord-trade", Type: TypeTradeIn,
		CustomerID: "cust-2", StoreID: "store-1", LockID: "lck-trade",
		Items: []LineItem{{SKU: "NECKLACE-A", Quantity: 1, WeightMG: 10000}},
	})
	svc.VerifyTradeIn("ord-trade", TradeInDetail{OldWeightMG: 3000, Purity: 999})

	settled, err := svc.Settle(SettleRequest{OrderID: "ord-trade", IdempotencyKey: "idem-trade"})
	if err != nil {
		t.Fatalf("Settle: %v", err)
	}
	if settled.Status != StatusSettled {
		t.Errorf("expected settled, got %s", settled.Status)
	}
	// itemValue = 10000mg * 75000 / 1000 = 750000 (¥7500)
	// makingCharge = 750000 * 1500 / 10000 = 112500
	// oldGoldCredit = 3000 * 999 * 75000 / 1000000 = 224775
	// settleAmount = 750000 + 112500 - 224775 = 637725
	if settled.SettleAmount != 637725 {
		t.Errorf("expected settle amount 637725, got %d", settled.SettleAmount)
	}
	item, _ := inv.Get("store-1", "NECKLACE-A")
	if item.Available != 4 {
		t.Errorf("expected 4 available, got %d", item.Available)
	}
}

func TestSettle_LockExpired_Cancelled(t *testing.T) {
	svc, _, locks, inv := newTestService(t, 40*time.Millisecond)
	locks.CreateLock("lck-exp", "GOLD999", time.Now())
	inv.AddStock("store-1", "NECKLACE-A", 5, 1)

	svc.Create(CreateRequest{
		OrderID: "ord-exp", Type: TypeSale,
		CustomerID: "cust-3", StoreID: "store-1", LockID: "lck-exp",
		Items: []LineItem{{SKU: "NECKLACE-A", Quantity: 1, WeightMG: 5000}},
	})
	time.Sleep(50 * time.Millisecond)

	_, err := svc.Settle(SettleRequest{OrderID: "ord-exp", IdempotencyKey: "idem-exp"})
	if err == nil {
		t.Fatal("expected error on expired lock")
	}
	ord2, _ := svc.Get("ord-exp")
	if ord2.Status != StatusCancelled {
		t.Errorf("expected cancelled, got %s", ord2.Status)
	}
	item, _ := inv.Get("store-1", "NECKLACE-A")
	if item.Available != 5 {
		t.Errorf("expected 5 available (unchanged), got %d", item.Available)
	}
}

func TestSettle_Idempotent(t *testing.T) {
	svc, _, locks, inv := newTestService(t, 5*time.Minute)
	locks.CreateLock("lck-idem", "GOLD999", time.Now())
	inv.AddStock("store-1", "RING-B", 3, 1)

	svc.Create(CreateRequest{
		OrderID: "ord-idem", Type: TypeSale,
		CustomerID: "cust-4", StoreID: "store-1", LockID: "lck-idem",
		Items: []LineItem{{SKU: "RING-B", Quantity: 1, WeightMG: 3000}},
	})

	first, err := svc.Settle(SettleRequest{OrderID: "ord-idem", IdempotencyKey: "key-1"})
	if err != nil {
		t.Fatalf("first Settle: %v", err)
	}
	second, err := svc.Settle(SettleRequest{OrderID: "ord-idem", IdempotencyKey: "key-1"})
	if err != nil {
		t.Fatalf("second Settle: %v", err)
	}
	if first.SettleAmount != second.SettleAmount {
		t.Error("idempotent settle returned different amounts")
	}
	item, _ := inv.Get("store-1", "RING-B")
	if item.Available != 2 {
		t.Errorf("expected 2 available after single deduction, got %d", item.Available)
	}
}

func TestSettle_InsufficientInventory_Failed(t *testing.T) {
	svc, _, locks, inv := newTestService(t, 5*time.Minute)
	locks.CreateLock("lck-fail", "GOLD999", time.Now())
	inv.AddStock("store-1", "COIN-1OZ", 1, 1)

	svc.Create(CreateRequest{
		OrderID: "ord-fail", Type: TypeSale,
		CustomerID: "cust-5", StoreID: "store-1", LockID: "lck-fail",
		Items: []LineItem{{SKU: "COIN-1OZ", Quantity: 2, WeightMG: 31100}},
	})

	_, err := svc.Settle(SettleRequest{OrderID: "ord-fail", IdempotencyKey: "key-fail"})
	if err == nil {
		t.Fatal("expected error for insufficient inventory")
	}
	ord, _ := svc.Get("ord-fail")
	if ord.Status != StatusFailed {
		t.Errorf("expected failed, got %s", ord.Status)
	}
	item, _ := inv.Get("store-1", "COIN-1OZ")
	if item.Available != 1 {
		t.Errorf("expected 1 available after rollback, got %d", item.Available)
	}
	// Retry with same key returns the cached failed result without re-processing.
	retried, err := svc.Settle(SettleRequest{OrderID: "ord-fail", IdempotencyKey: "key-fail"})
	if err != nil {
		t.Fatalf("expected no error on idempotent retry, got %v", err)
	}
	if retried.Status != StatusFailed {
		t.Errorf("expected failed status on retry, got %s", retried.Status)
	}
	// A different idempotency key for the same failed order must error.
	_, err = svc.Settle(SettleRequest{OrderID: "ord-fail", IdempotencyKey: "key-other"})
	if err == nil {
		t.Fatal("expected error when using a different key on a terminal order")
	}
}

func TestSettle_RollbackOnPartialReserve(t *testing.T) {
	svc, _, locks, inv := newTestService(t, 5*time.Minute)
	locks.CreateLock("lck-multi", "GOLD999", time.Now())
	inv.AddStock("store-1", "SKU-X", 2, 1)

	svc.Create(CreateRequest{
		OrderID: "ord-multi", Type: TypeSale,
		CustomerID: "cust-6", StoreID: "store-1", LockID: "lck-multi",
		Items: []LineItem{
			{SKU: "SKU-X", Quantity: 2, WeightMG: 5000},
			{SKU: "SKU-Y", Quantity: 1, WeightMG: 5000},
		},
	})

	_, err := svc.Settle(SettleRequest{OrderID: "ord-multi", IdempotencyKey: "key-multi"})
	if err == nil {
		t.Fatal("expected error when SKU-Y has no stock")
	}
	ord, _ := svc.Get("ord-multi")
	if ord.Status != StatusFailed {
		t.Errorf("expected failed, got %s", ord.Status)
	}
	itemX, _ := inv.Get("store-1", "SKU-X")
	if itemX.Available != 2 || itemX.Reserved != 0 {
		t.Errorf("expected 2/0 for SKU-X after rollback, got %d/%d", itemX.Available, itemX.Reserved)
	}
}

func TestSettle_ConcurrentSameKey_SingleDeduction(t *testing.T) {
	svc, _, locks, inv := newTestService(t, 5*time.Minute)
	locks.CreateLock("lck-conc", "GOLD999", time.Now())
	inv.AddStock("store-1", "BAR-10G", 1, 1)

	svc.Create(CreateRequest{
		OrderID: "ord-conc", Type: TypeSale,
		CustomerID: "cust-7", StoreID: "store-1", LockID: "lck-conc",
		Items: []LineItem{{SKU: "BAR-10G", Quantity: 1, WeightMG: 10000}},
	})

	var success int64
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.Settle(SettleRequest{OrderID: "ord-conc", IdempotencyKey: "key-conc"})
			if err == nil {
				atomic.AddInt64(&success, 1)
			}
		}()
	}
	wg.Wait()

	if success != 10 {
		t.Errorf("expected all 10 idempotent calls to succeed, got %d", success)
	}
	item, _ := inv.Get("store-1", "BAR-10G")
	if item.Available != 0 {
		t.Errorf("expected 0 available after single deduction, got %d", item.Available)
	}
}
