package inventory

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

func TestReserve_Success(t *testing.T) {
	s := NewStore()
	s.AddStock("store1", "NECKLACE-A", 10, 3)

	r, err := s.Reserve("res-1", "store1", "NECKLACE-A", 4)
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if r.Status != ReservationActive {
		t.Errorf("expected active, got %s", r.Status)
	}
	item, _ := s.Get("store1", "NECKLACE-A")
	if item.Available != 6 {
		t.Errorf("expected 6 available, got %d", item.Available)
	}
	if item.Reserved != 4 {
		t.Errorf("expected 4 reserved, got %d", item.Reserved)
	}
}

func TestReserve_InsufficientStock(t *testing.T) {
	s := NewStore()
	s.AddStock("store1", "RING-B", 3, 1)

	_, err := s.Reserve("res-2", "store1", "RING-B", 5)
	if err == nil {
		t.Fatal("expected insufficient stock error")
	}
	// Stock unchanged after failed reserve.
	item, _ := s.Get("store1", "RING-B")
	if item.Available != 3 || item.Reserved != 0 {
		t.Errorf("expected 3/0, got %d/%d", item.Available, item.Reserved)
	}
}

func TestConcurrentReserve_NoOversell(t *testing.T) {
	s := NewStore()
	s.AddStock("store1", "BAR-10G", 100, 10)

	var success, fail int64
	var wg sync.WaitGroup
	for i := 0; i < 300; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := s.Reserve(fmt.Sprintf("r-%d", i), "store1", "BAR-10G", 1)
			if err == nil {
				atomic.AddInt64(&success, 1)
			} else {
				atomic.AddInt64(&fail, 1)
			}
		}(i)
	}
	wg.Wait()

	if success != 100 {
		t.Errorf("expected 100 successful reserves, got %d", success)
	}
	if fail != 200 {
		t.Errorf("expected 200 failures, got %d", fail)
	}
	item, _ := s.Get("store1", "BAR-10G")
	if item.Available != 0 {
		t.Errorf("expected 0 available, got %d", item.Available)
	}
	if item.Reserved != 100 {
		t.Errorf("expected 100 reserved, got %d", item.Reserved)
	}
}

func TestTransfer_Success(t *testing.T) {
	s := NewStore()
	s.AddStock("storeA", "COIN-1OZ", 10, 2)
	s.AddStock("storeB", "COIN-1OZ", 5, 2)

	if err := s.Transfer("t-1", "storeA", "storeB", "COIN-1OZ", 4); err != nil {
		t.Fatalf("Transfer: %v", err)
	}
	from, _ := s.Get("storeA", "COIN-1OZ")
	to, _ := s.Get("storeB", "COIN-1OZ")
	if from.Available != 6 {
		t.Errorf("expected 6 at source, got %d", from.Available)
	}
	if to.Available != 9 {
		t.Errorf("expected 9 at dest, got %d", to.Available)
	}
}

func TestRollback_RestoresStock(t *testing.T) {
	s := NewStore()
	s.AddStock("store1", "BAR-50G", 10, 2)

	if _, err := s.Reserve("rb-1", "store1", "BAR-50G", 5); err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if err := s.Rollback("rb-1"); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	item, _ := s.Get("store1", "BAR-50G")
	if item.Available != 10 {
		t.Errorf("expected 10 available after rollback, got %d", item.Available)
	}
	if item.Reserved != 0 {
		t.Errorf("expected 0 reserved after rollback, got %d", item.Reserved)
	}
	// Rolling back an already-rolled-back reservation should error.
	if err := s.Rollback("rb-1"); err == nil {
		t.Fatal("expected error on double rollback")
	}
}
