package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"goldretail/internal/background"
	"goldretail/internal/finance"
	"goldretail/internal/inventory"
	"goldretail/internal/order"
	"goldretail/internal/pricing"
	"goldretail/internal/quota"
	"goldretail/internal/risk"
)

const defaultPort = "49864"

// Server is the HTTP entry point wiring all domain services.
type Server struct {
	board   *pricing.PriceBoard
	locks   *pricing.LockManager
	inv     *inventory.Store
	orders  *order.Service
	qm      *quota.Manager
	fin     *finance.Service
	riskEng *risk.Engine
	sched   *background.Scheduler
	mux     *http.ServeMux
}

// New assembles the full service graph with sensible defaults.
func New() *Server {
	board := pricing.NewPriceBoard()
	locks := pricing.NewLockManager(board, 200, 5*time.Minute)
	inv := inventory.NewStore()
	fin := finance.NewService()
	riskEng := risk.NewEngine(risk.Config{
		LargeAmountThreshold: 1000000,
		FrequentCount:        3,
		FrequentWindow:       10 * time.Minute,
	})
	orders := order.NewService(locks, board, inv, fin, riskEng, 1500)
	qm := quota.NewManager()
	sched := background.NewScheduler(locks, inv, orders, qm, fin)

	s := &Server{
		board:   board,
		locks:   locks,
		inv:     inv,
		orders:  orders,
		qm:      qm,
		fin:     fin,
		riskEng: riskEng,
		sched:   sched,
		mux:     http.NewServeMux(),
	}
	s.routes()
	return s
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)

	s.mux.HandleFunc("POST /api/prices", s.handleSetPrice)
	s.mux.HandleFunc("GET /api/prices/{sku}", s.handleGetPrice)

	s.mux.HandleFunc("POST /api/price-locks", s.handleCreateLock)

	s.mux.HandleFunc("POST /api/orders", s.handleCreateOrder)
	s.mux.HandleFunc("POST /api/orders/{id}/verify", s.handleVerifyOrder)
	s.mux.HandleFunc("POST /api/orders/{id}/settle", s.handleSettleOrder)
	s.mux.HandleFunc("POST /api/orders/{id}/cancel", s.handleCancelOrder)
	s.mux.HandleFunc("GET /api/orders/{id}", s.handleGetOrder)

	s.mux.HandleFunc("POST /api/inventory/restock", s.handleRestock)
	s.mux.HandleFunc("POST /api/inventory/transfer", s.handleTransfer)
	s.mux.HandleFunc("GET /api/inventory/{store}/{sku}", s.handleGetInventory)
	s.mux.HandleFunc("GET /api/inventory/suggestions", s.handleRestockSuggestions)

	s.mux.HandleFunc("POST /api/quota/limits", s.handleSetQuotaLimit)
	s.mux.HandleFunc("POST /api/quota/reserve", s.handleQuotaReserve)
	s.mux.HandleFunc("POST /api/quota/release", s.handleQuotaRelease)
	s.mux.HandleFunc("GET /api/quota/{product}/{tier}", s.handleGetQuota)

	s.mux.HandleFunc("GET /api/finance/settlements", s.handleListSettlements)
	s.mux.HandleFunc("POST /api/finance/reconcile", s.handleReconcile)

	s.mux.HandleFunc("GET /api/risk/flags", s.handleRiskFlags)
}

// ServeHTTP dispatches to the internal mux.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

// StartBackground launches the scheduler.
func (s *Server) StartBackground(ctx context.Context) {
	s.sched.Start(ctx)
}

// StopBackground shuts down the scheduler.
func (s *Server) StopBackground() {
	s.sched.Stop()
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type setPriceRequest struct {
	SKU   string `json:"sku"`
	Price int64  `json:"price"`
}

func (s *Server) handleSetPrice(w http.ResponseWriter, r *http.Request) {
	var req setPriceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	if req.SKU == "" {
		writeError(w, http.StatusBadRequest, "sku required")
		return
	}
	bps := s.board.SetPrice(req.SKU, pricing.Amount(req.Price), time.Now())
	writeJSON(w, http.StatusOK, map[string]any{
		"sku":        req.SKU,
		"price":      req.Price,
		"change_bps": bps,
		"updated_at": time.Now(),
	})
}

func (s *Server) handleGetPrice(w http.ResponseWriter, r *http.Request) {
	sku := r.PathValue("sku")
	price, ok := s.board.GetPrice(sku)
	if !ok {
		writeError(w, http.StatusNotFound, "price not set")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sku":   sku,
		"price": int64(price),
	})
}

type createLockRequest struct {
	LockID string `json:"lock_id"`
	SKU    string `json:"sku"`
}

func (s *Server) handleCreateLock(w http.ResponseWriter, r *http.Request) {
	var req createLockRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	lockID := req.LockID
	if lockID == "" {
		lockID = strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	lock, err := s.locks.CreateLock(lockID, req.SKU, time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"lock_id":    lock.ID,
		"sku":        lock.SKU,
		"price":      int64(lock.Price),
		"expires_at": lock.ExpiresAt,
		"status":     string(lock.Status),
	})
}

type createOrderRequest struct {
	OrderID    string           `json:"order_id"`
	Type       string           `json:"type"`
	CustomerID string           `json:"customer_id"`
	StoreID    string           `json:"store_id"`
	LockID     string           `json:"lock_id"`
	Items      []order.LineItem `json:"items"`
}

func (s *Server) handleCreateOrder(w http.ResponseWriter, r *http.Request) {
	var req createOrderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	ord, err := s.orders.Create(order.CreateRequest{
		OrderID:    req.OrderID,
		Type:       order.Type(req.Type),
		CustomerID: req.CustomerID,
		StoreID:    req.StoreID,
		LockID:     req.LockID,
		Items:      req.Items,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, ord)
}

type verifyRequest struct {
	OldWeightMG int64 `json:"old_weight_mg"`
	Purity      int   `json:"purity"`
}

func (s *Server) handleVerifyOrder(w http.ResponseWriter, r *http.Request) {
	orderID := r.PathValue("id")
	var req verifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	ord, err := s.orders.VerifyTradeIn(orderID, order.TradeInDetail{
		OldWeightMG: req.OldWeightMG,
		Purity:      req.Purity,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ord)
}

type settleRequest struct {
	IdempotencyKey string `json:"idempotency_key"`
}

func (s *Server) handleSettleOrder(w http.ResponseWriter, r *http.Request) {
	orderID := r.PathValue("id")
	var req settleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	if req.IdempotencyKey == "" {
		req.IdempotencyKey = orderID + ":" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	ord, err := s.orders.Settle(order.SettleRequest{
		OrderID:        orderID,
		IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "cancelled") {
			status = http.StatusConflict
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ord)
}

type cancelRequest struct {
	Reason string `json:"reason"`
}

func (s *Server) handleCancelOrder(w http.ResponseWriter, r *http.Request) {
	orderID := r.PathValue("id")
	var req cancelRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		req.Reason = "manual_cancel"
	}
	ord, err := s.orders.Cancel(orderID, req.Reason)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ord)
}

func (s *Server) handleGetOrder(w http.ResponseWriter, r *http.Request) {
	orderID := r.PathValue("id")
	ord, ok := s.orders.Get(orderID)
	if !ok {
		writeError(w, http.StatusNotFound, "order not found")
		return
	}
	writeJSON(w, http.StatusOK, ord)
}

type restockRequest struct {
	StoreID   string `json:"store_id"`
	SKU       string `json:"sku"`
	Quantity  int64  `json:"quantity"`
	Threshold int64  `json:"threshold"`
}

func (s *Server) handleRestock(w http.ResponseWriter, r *http.Request) {
	var req restockRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	s.inv.AddStock(req.StoreID, req.SKU, inventory.Quantity(req.Quantity), inventory.Quantity(req.Threshold))
	item, _ := s.inv.Get(req.StoreID, req.SKU)
	writeJSON(w, http.StatusOK, item)
}

type transferRequest struct {
	TransferID string `json:"transfer_id"`
	FromStore  string `json:"from_store"`
	ToStore    string `json:"to_store"`
	SKU        string `json:"sku"`
	Quantity   int64  `json:"quantity"`
}

func (s *Server) handleTransfer(w http.ResponseWriter, r *http.Request) {
	var req transferRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	if err := s.inv.Transfer(req.TransferID, req.FromStore, req.ToStore, req.SKU, inventory.Quantity(req.Quantity)); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "transferred"})
}

func (s *Server) handleGetInventory(w http.ResponseWriter, r *http.Request) {
	store := r.PathValue("store")
	sku := r.PathValue("sku")
	item, ok := s.inv.Get(store, sku)
	if !ok {
		writeError(w, http.StatusNotFound, "inventory not found")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleRestockSuggestions(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.inv.SuggestRestock())
}

type quotaLimitRequest struct {
	Product string `json:"product"`
	Tier    string `json:"tier"`
	Limit   int64  `json:"limit"`
}

func (s *Server) handleSetQuotaLimit(w http.ResponseWriter, r *http.Request) {
	var req quotaLimitRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	s.qm.SetDailyLimit(req.Product, quota.Tier(req.Tier), req.Limit)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type quotaReserveRequest struct {
	ReservationID string `json:"reservation_id"`
	Product       string `json:"product"`
	CustomerID    string `json:"customer_id"`
	Tier          string `json:"tier"`
	Quantity      int64  `json:"quantity"`
}

func (s *Server) handleQuotaReserve(w http.ResponseWriter, r *http.Request) {
	var req quotaReserveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	res, err := s.qm.Reserve(req.ReservationID, req.Product, req.CustomerID, quota.Tier(req.Tier), req.Quantity)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type quotaReleaseRequest struct {
	ReservationID string `json:"reservation_id"`
}

func (s *Server) handleQuotaRelease(w http.ResponseWriter, r *http.Request) {
	var req quotaReleaseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	res, err := s.qm.Release(req.ReservationID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetQuota(w http.ResponseWriter, r *http.Request) {
	product := r.PathValue("product")
	tier := r.PathValue("tier")
	q, ok := s.qm.GetQuota(product, quota.Tier(tier))
	if !ok {
		writeError(w, http.StatusNotFound, "quota not configured")
		return
	}
	writeJSON(w, http.StatusOK, q)
}

func (s *Server) handleListSettlements(w http.ResponseWriter, _ *http.Request) {
	entries := s.fin.Reconcile(0)
	writeJSON(w, http.StatusOK, entries)
}

func (s *Server) handleReconcile(w http.ResponseWriter, _ *http.Request) {
	entries := s.fin.Reconcile(200)
	writeJSON(w, http.StatusOK, entries)
}

func (s *Server) handleRiskFlags(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.riskEng.Flags())
}
