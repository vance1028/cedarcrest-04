# Gold Retail Backend

A production-grade Go HTTP backend for gold retail operations, supporting store
clerks, inventory managers, finance, and headquarters risk-control roles. It
handles price-locked trade-in and jewelry sales, serialized inventory deduction,
bank-channel quota with waitlisting, settlement reconciliation, and risk flagging
— all with idempotent settlement and automatic failure recovery.

## Features

- **Price Lock** — short-lived price guarantees with TTL and volatility-based
  invalidation. If the board price moves beyond a threshold or the window
  expires, the lock auto-invalidates and the order must re-lock.
- **Orders** — sale and trade-in (以旧换新) orders with a state machine:
  `locked → verified → settled` (or `cancelled` / `failed`).
- **Inventory** — per-SKU serialized deduction preventing overselling, atomic
  inter-store transfers, and automatic restock suggestions below threshold.
- **Quota & Waitlist** — bank-channel reservations for gold bars/coins with
  daily limits per customer tier. Exhausted quota enters a FIFO waitlist that is
  backfilled on release.
- **Finance** — settlement records capturing locked vs. actual price
  differences, with batch reconciliation flagging variances.
- **Risk Control** — flags large single transactions and short-term frequent
  transactions for review.
- **Background Jobs** — periodic lock sweep, expired-order cancellation, restock
  suggestions, reconciliation, and daily quota reset.
- **Idempotency** — every settlement carries an idempotency key; retries with
  the same key return the cached result without duplicate deductions or shipments.

## Project Layout

```
cmd/server/          HTTP server entry point
internal/pricing/    Price board and price-lock manager
internal/inventory/  Serialized stock deduction, transfer, restock
internal/order/      Order state machine and settlement orchestration
internal/quota/      Daily quota allocation with FIFO waitlist
internal/risk/       Transaction risk flagging
internal/finance/    Settlement records and reconciliation
internal/background/ Periodic job scheduler
internal/server/     HTTP routing and handlers
```

## Quick Start

```bash
go run ./cmd/server
```

The server listens on port `49864` by default. Set `PORT` to override.

## API Overview

| Method | Path | Description |
|--------|------|-------------|
| GET    | `/api/health` | Health check |
| POST   | `/api/prices` | Set gold price for a SKU |
| GET    | `/api/prices/{sku}` | Get current price |
| POST   | `/api/price-locks` | Create a price lock |
| POST   | `/api/orders` | Create a sale or trade-in order |
| POST   | `/api/orders/{id}/verify` | Verify trade-in old gold |
| POST   | `/api/orders/{id}/settle` | Settle with idempotency key |
| POST   | `/api/orders/{id}/cancel` | Cancel an order |
| GET    | `/api/orders/{id}` | Get order details |
| POST   | `/api/inventory/restock` | Add stock |
| POST   | `/api/inventory/transfer` | Transfer between stores |
| GET    | `/api/inventory/{store}/{sku}` | Check stock levels |
| GET    | `/api/inventory/suggestions` | Restock suggestions |
| POST   | `/api/quota/limits` | Set daily quota |
| POST   | `/api/quota/reserve` | Reserve quota (or waitlist) |
| POST   | `/api/quota/release` | Release & backfill waitlist |
| GET    | `/api/quota/{product}/{tier}` | Check quota status |
| GET    | `/api/finance/settlements` | List settlements |
| POST   | `/api/finance/reconcile` | Run reconciliation |
| GET    | `/api/risk/flags` | List risk flags |

### Example: Sale Flow

```bash
# 1. Set the gold price (¥750.00/g = 75000 cents)
curl -X POST localhost:49864/api/prices \
  -d '{"sku":"GOLD999","price":75000}'

# 2. Lock the price
curl -X POST localhost:49864/api/price-locks \
  -d '{"lock_id":"lck-1","sku":"GOLD999"}'

# 3. Add inventory
curl -X POST localhost:49864/api/inventory/restock \
  -d '{"store_id":"store-1","sku":"NECKLACE-A","quantity":10,"threshold":3}'

# 4. Create order
curl -X POST localhost:49864/api/orders \
  -d '{"order_id":"ord-1","type":"sale","customer_id":"cust-1","store_id":"store-1","lock_id":"lck-1","items":[{"sku":"NECKLACE-A","quantity":1,"weight_mg":5000}]}'

# 5. Settle
curl -X POST localhost:49864/api/orders/ord-1/settle \
  -d '{"idempotency_key":"key-1"}'
```

## Testing

```bash
go test -timeout=120s -count=1 ./...
```

Tests cover normal paths, error paths, state transitions, concurrent
deduction (no overselling), idempotent settlement, lock expiry/volatility
cancellation, inventory rollback on partial failure, and quota waitlist
backfill — all without external services.

## Docker

```bash
docker build -t goldretail .
docker run -p 49864:49864 goldretail
```

The Dockerfile uses a multi-stage build with `golang:1.26` and `alpine:3.20`,
producing a minimal static binary. To build for multiple architectures:

```bash
docker buildx build --platform linux/amd64,linux/arm64 -t goldretail .
```
