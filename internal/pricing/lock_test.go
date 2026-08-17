package pricing

import (
	"testing"
	"time"
)

func TestCreateLock_Success(t *testing.T) {
	board := NewPriceBoard()
	board.SetPrice("GOLD999", 75000, time.Now()) // ¥750.00/g
	lm := NewLockManager(board, 200, 5*time.Minute)

	lock, err := lm.CreateLock("lock-1", "GOLD999", time.Now())
	if err != nil {
		t.Fatalf("CreateLock: %v", err)
	}
	if lock.Status != LockActive {
		t.Errorf("expected active, got %s", lock.Status)
	}
	if lock.Price != 75000 {
		t.Errorf("expected price 75000, got %d", lock.Price)
	}
	if !lock.ExpiresAt.After(lock.CreatedAt) {
		t.Error("expiry must be after creation")
	}
}

func TestValidate_ExpiredLock(t *testing.T) {
	board := NewPriceBoard()
	board.SetPrice("GOLD999", 75000, time.Now())
	lm := NewLockManager(board, 200, 50*time.Millisecond)

	_, err := lm.CreateLock("lock-2", "GOLD999", time.Now())
	if err != nil {
		t.Fatalf("CreateLock: %v", err)
	}
	time.Sleep(60 * time.Millisecond)

	if _, err := lm.Validate("lock-2", time.Now()); err == nil {
		t.Fatal("expected expired error, got nil")
	}

	got, ok := lm.Get("lock-2")
	if !ok {
		t.Fatal("lock not found")
	}
	if got.Status != LockExpired {
		t.Errorf("expected expired status, got %s", got.Status)
	}
}

func TestValidate_VolatilityInvalidated(t *testing.T) {
	board := NewPriceBoard()
	now := time.Now()
	board.SetPrice("GOLD999", 75000, now)
	lm := NewLockManager(board, 200, 5*time.Minute) // 2% threshold

	if _, err := lm.CreateLock("lock-3", "GOLD999", now); err != nil {
		t.Fatalf("CreateLock: %v", err)
	}

	// Move price up 5% — exceeds the 2% volatility threshold.
	board.SetPrice("GOLD999", 78750, time.Now())

	if _, err := lm.Validate("lock-3", time.Now()); err == nil {
		t.Fatal("expected invalidated error, got nil")
	}

	got, _ := lm.Get("lock-3")
	if got.Status != LockInvalidated {
		t.Errorf("expected invalidated, got %s", got.Status)
	}
}

func TestSweepExpired(t *testing.T) {
	board := NewPriceBoard()
	board.SetPrice("GOLD999", 75000, time.Now())
	lm := NewLockManager(board, 200, 30*time.Millisecond)

	for i := 0; i < 3; i++ {
		lm.CreateLock("sweep-"+string(rune('A'+i)), "GOLD999", time.Now())
	}
	time.Sleep(40 * time.Millisecond)

	swept := lm.SweepExpired(time.Now())
	if swept != 3 {
		t.Errorf("expected 3 swept, got %d", swept)
	}
	// Idempotent: second sweep finds nothing new.
	if swept2 := lm.SweepExpired(time.Now()); swept2 != 0 {
		t.Errorf("expected 0 on re-sweep, got %d", swept2)
	}
}

func TestMarkUsed_PreventsReuse(t *testing.T) {
	board := NewPriceBoard()
	board.SetPrice("GOLD999", 75000, time.Now())
	lm := NewLockManager(board, 200, 5*time.Minute)

	lm.CreateLock("lock-4", "GOLD999", time.Now())
	if err := lm.MarkUsed("lock-4"); err != nil {
		t.Fatalf("MarkUsed: %v", err)
	}
	if _, err := lm.Validate("lock-4", time.Now()); err == nil {
		t.Fatal("expected used error on re-validate, got nil")
	}
	got, _ := lm.Get("lock-4")
	if got.Status != LockUsed {
		t.Errorf("expected used, got %s", got.Status)
	}
}
