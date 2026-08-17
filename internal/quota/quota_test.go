package quota

import (
	"testing"
)

func TestReserve_Success(t *testing.T) {
	m := NewManager()
	m.SetDailyLimit("GOLDBAR-10G", TierVIP, 5)

	r, err := m.Reserve("res-1", "GOLDBAR-10G", "cust-1", TierVIP, 3)
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if r.Status != StatusAllocated {
		t.Errorf("expected allocated, got %s", r.Status)
	}
	q, _ := m.GetQuota("GOLDBAR-10G", TierVIP)
	if q.Remaining != 2 {
		t.Errorf("expected 2 remaining, got %d", q.Remaining)
	}
}

func TestReserve_WaitlistWhenExhausted(t *testing.T) {
	m := NewManager()
	m.SetDailyLimit("GOLDBAR-10G", TierStandard, 2)

	m.Reserve("res-2a", "GOLDBAR-10G", "cust-a", TierStandard, 2)
	r, err := m.Reserve("res-2b", "GOLDBAR-10G", "cust-b", TierStandard, 1)
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if r.Status != StatusWaitlisted {
		t.Errorf("expected waitlisted, got %s", r.Status)
	}
	if m.WaitlistLength() != 1 {
		t.Errorf("expected 1 waitlisted, got %d", m.WaitlistLength())
	}
}

func TestRelease_BackfillWaitlist(t *testing.T) {
	m := NewManager()
	m.SetDailyLimit("GOLDBAR-10G", TierGold, 2)

	m.Reserve("r-alloc", "GOLDBAR-10G", "cust-a", TierGold, 2)
	waitRes, _ := m.Reserve("r-wait", "GOLDBAR-10G", "cust-b", TierGold, 1)
	if waitRes.Status != StatusWaitlisted {
		t.Fatalf("expected waitlisted, got %s", waitRes.Status)
	}

	if _, err := m.Release("r-alloc"); err != nil {
		t.Fatalf("Release: %v", err)
	}

	got, _ := m.GetReservation("r-wait")
	if got.Status != StatusAllocated {
		t.Errorf("expected backfilled to allocated, got %s", got.Status)
	}
	q, _ := m.GetQuota("GOLDBAR-10G", TierGold)
	if q.Remaining != 1 {
		t.Errorf("expected 1 remaining after backfill, got %d", q.Remaining)
	}
}

func TestResetDaily_RestoresQuota(t *testing.T) {
	m := NewManager()
	m.SetDailyLimit("GOLDCOIN-1OZ", TierStandard, 10)

	m.Reserve("r-drain", "GOLDCOIN-1OZ", "cust-x", TierStandard, 7)
	q, _ := m.GetQuota("GOLDCOIN-1OZ", TierStandard)
	if q.Remaining != 3 {
		t.Fatalf("expected 3 remaining, got %d", q.Remaining)
	}

	m.ResetDaily()
	q, _ = m.GetQuota("GOLDCOIN-1OZ", TierStandard)
	if q.Remaining != 10 {
		t.Errorf("expected 10 after reset, got %d", q.Remaining)
	}
}
