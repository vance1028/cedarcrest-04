package background

import (
	"context"
	"log"
	"sync"
	"time"

	"goldretail/internal/finance"
	"goldretail/internal/inventory"
	"goldretail/internal/order"
	"goldretail/internal/pricing"
	"goldretail/internal/quota"
)

// Scheduler runs periodic background jobs for lock sweep, order expiry,
// restock suggestions, reconciliation, and daily quota reset.
type Scheduler struct {
	locks  *pricing.LockManager
	inv    *inventory.Store
	orders *order.Service
	qm     *quota.Manager
	fin    *finance.Service
	mu     sync.Mutex
	jobs   []scheduledJob
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

type scheduledJob struct {
	name     string
	interval time.Duration
	fn       func(context.Context)
}

// NewScheduler creates a scheduler wired to the given domain services.
func NewScheduler(locks *pricing.LockManager, inv *inventory.Store, orders *order.Service, qm *quota.Manager, fin *finance.Service) *Scheduler {
	s := &Scheduler{
		locks:  locks,
		inv:    inv,
		orders: orders,
		qm:     qm,
		fin:    fin,
	}
	s.jobs = []scheduledJob{
		{name: "lock_sweep", interval: 5 * time.Second, fn: s.lockSweep},
		{name: "expire_orders", interval: 10 * time.Second, fn: s.expireOrders},
		{name: "restock_check", interval: 30 * time.Second, fn: s.restockCheck},
		{name: "reconcile", interval: 60 * time.Second, fn: s.reconcile},
		{name: "quota_reset", interval: 24 * time.Hour, fn: s.quotaReset},
	}
	return s
}

// Start launches all background jobs. It is safe to call once.
func (s *Scheduler) Start(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	for _, job := range s.jobs {
		job := job
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			ticker := time.NewTicker(job.interval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					job.fn(ctx)
				}
			}
		}()
	}
}

// Stop signals all background jobs to shut down and waits for them to finish.
func (s *Scheduler) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		s.wg.Wait()
	}
}

func (s *Scheduler) lockSweep(_ context.Context) {
	n := s.locks.SweepExpired(time.Now())
	if n > 0 {
		log.Printf("background: swept %d expired price locks", n)
	}
}

func (s *Scheduler) expireOrders(_ context.Context) {
	n := s.orders.CancelExpiredOrders(time.Now())
	if n > 0 {
		log.Printf("background: cancelled %d orders with expired locks", n)
	}
}

func (s *Scheduler) restockCheck(_ context.Context) {
	suggestions := s.inv.SuggestRestock()
	if len(suggestions) > 0 {
		log.Printf("background: %d restock suggestions", len(suggestions))
	}
}

func (s *Scheduler) reconcile(_ context.Context) {
	entries := s.fin.Reconcile(200)
	variance := 0
	for _, e := range entries {
		if e.Status == "variance" {
			variance++
		}
	}
	if variance > 0 {
		log.Printf("background: reconciliation found %d variance entries", variance)
	}
}

func (s *Scheduler) quotaReset(_ context.Context) {
	s.qm.ResetDaily()
	log.Printf("background: daily quota reset complete")
}
