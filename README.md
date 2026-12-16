# flash-sale

[![CI](https://github.com/Siddhesh-source/flash_sale/actions/workflows/ci.yml/badge.svg)](https://github.com/Siddhesh-source/flash_sale/actions/workflows/ci.yml)

A flash-sale inventory engine in Go: Redis for fast admission, Postgres as the record, WebSockets for live stock, and OpenTelemetry, Prometheus and Grafana for observability.

> **Status: being rebuilt.** An audit found the original code didn't compile and that its "zero overselling" promise was broken in seven places ([audit](docs/OVERHAUL.md#2-audit-where-it-stands-today)). It now builds and its unit tests pass; the reserve/confirm/release flow is being rebuilt phase by phase ([plan](docs/OVERHAUL.md), [progress](docs/PROGRESS.md)). **No performance or reliability numbers are published until they are measured.**

## The problem

A flash sale is a concurrency problem with money attached: a thousand items, tens of thousands of people, one second. A correct system must never sell more than it has (**no overselling**), must stay fast while almost everyone is told "sold out", and must recover cleanly when a component fails.

## The design (target)

One idea: **one state machine, enforced twice.**

- **Redis is the fast gate.** Every reservation step (reserve, confirm, release, expire) is a single Lua script that checks the reservation's state and changes it in one atomic step, so no step can happen twice.
- **Postgres is the hard invariant.** A `CHECK (held + sold <= total_stock)` constraint and conditional updates mean that **even if Redis is wrong, the database refuses to oversell.**

```mermaid
stateDiagram-v2
    [*] --> RESERVED: reserve
    RESERVED --> CONFIRMED: confirm
    RESERVED --> RELEASED: release
    RESERVED --> EXPIRED: hold timed out
    CONFIRMED --> PAID: payment ok
    CONFIRMED --> FAILED: payment failed
```

Stock returns to the pool on exactly three edges (released, expired, failed), each at most once per reservation. The full design, the proof plan and the benchmarks are in [`docs/OVERHAUL.md`](docs/OVERHAUL.md).

## What works today

| Area | State |
|---|---|
| Build, vet, lint, unit tests | ✅ Green in CI |
| Configuration | ✅ Environment variables, validated at startup |
| Postgres invariant | ✅ `CHECK (held + sold <= total_stock)`; hold, confirm, release and expire are single conditional statements, each safe to repeat. Tested against real Postgres, including 1,000 concurrent holds on 100 units |
| Schema migrations | ✅ Embedded goose migrations, applied on startup |
| Graceful shutdown | ✅ One context cancels every background worker on SIGINT/SIGTERM |
| WebSocket hub | ✅ Room and per-user fan-out, covered by tests including a goroutine-leak check |
| Reserve, confirm, release (HTTP) | ⚠️ The API still uses the old code path; it moves onto the new store next |
| Expiry, reconciliation | ⚠️ Known overselling bugs (C3, C5). Rebuilt in phase 4 |
| Auth | ⚠️ None yet: callers pass `user_id` themselves. Added in phase 5 |

## Getting started

**Prerequisites:** Go (see `go.mod`), Docker.

```bash
cp .env.example .env     # the Makefile loads it
make infra-up            # Redis, Postgres, Jaeger, Prometheus, Grafana
make run                 # API on http://localhost:8080 (run from the repo root)
```

`GET /healthz` returns `503` while startup reconciliation runs, then `200`.

| Service | URL |
|---|---|
| API | http://localhost:8080 |
| Grafana | http://localhost:3000 (`admin` / `admin`) |
| Prometheus | http://localhost:9090 |
| Jaeger | http://localhost:16686 |

## API (as currently implemented)

This documents today's routes. Phase 5 replaces caller-supplied `user_id` with authentication and adds an OpenAPI contract.

| Method and path | Body / query | Success |
|---|---|---|
| `POST /api/sales` | `{"name", "price_cents", "total_stock", "start_time", "end_time"}` | `201` sale |
| `GET /api/sales/{id}` | | `200` sale with `stats` (`available`, `reserved`, `total`) |
| `PATCH /api/sales/{id}/status` | `{"status"}` | `204` |
| `POST /api/sales/{id}/reserve` | `{"user_id", "item_id"}` (UUIDs), optional `Idempotency-Key` header | `201` reservation; `409` sold out; `429` rate limited |
| `POST /api/reservations/{id}/confirm` | optional `Idempotency-Key` header | `200` order |
| `DELETE /api/reservations/{id}` | | `204` |
| `POST /api/sales/{id}/waitlist` | `{"user_id"}` | `201` `{"position"}`; `409` if stock is available or already queued |
| `GET /api/sales/{id}/waitlist/position?user_id=` | | `200` `{"position"}` |
| `DELETE /api/sales/{id}/waitlist` | `{"user_id"}` | `204` |
| `GET /api/orders/{id}` | | `200` order |
| `GET /ws/sales/{id}?user_id=` | | WebSocket: `stock_update`, `sale_ended`, `waitlist_promoted`, `reservation_expiring` |
| `GET /healthz`, `GET /metrics` | | health; Prometheus metrics |

## Configuration

Environment variables (defaults in brackets):

| Variable | Purpose |
|---|---|
| `REDIS_URL` [`redis://localhost:6379`] | Redis connection |
| `DATABASE_URL` [`postgres://user:pass@localhost:5432/flashsale?sslmode=disable`] | Postgres connection |
| `SERVER_PORT` [`8080`] | HTTP port |
| `RESERVATION_TTL_SECONDS` [`600`] | How long a hold lasts |
| `RATE_LIMIT_CAPACITY` [`10`], `RATE_LIMIT_RATE_PER_SEC` [`2`] | Per-caller token bucket |
| `RECONCILIATION_INTERVAL_SECONDS` [`60`] | Redis/Postgres reconciliation interval |
| `OTLP_ENDPOINT` [`localhost:4317`], `APP_ENV` [`development`] | Tracing |
| `TEST_DATABASE_URL` (tests only) | Postgres for the store tests; they skip when it is unset |

## Development

```bash
make build              # compile to bin/
make test               # tests with the race detector (store tests need TEST_DATABASE_URL)
make test-integration   # tests against live Redis and Postgres (make infra-up first)
make test-chaos         # chaos tests via testcontainers (Docker)
make lint               # golangci-lint
make vet                # go vet, including tagged test files
```

Integration and chaos tests are behind build tags because they exercise the flows being rebuilt; they're replaced by the proof suite in [phase 6](docs/OVERHAUL.md#4-proof).

```
cmd/server/      entry point and wiring
internal/        api, reservation, inventory, waitlist, queue (expiry), worker (reconciler),
                 recovery, redis (client + Lua scripts), ratelimit, websocket, events,
                 store (Postgres state transitions),
                 audit, metrics, telemetry, config, models
migrations/      SQL schema (goose, embedded and applied on startup)
chaos/           chaos tests (build tag: chaos)
k6/              load-test scripts
grafana/         dashboards and provisioning
docs/            plan, progress, decisions, blog drafts
```

## Documentation

- [`docs/OVERHAUL.md`](docs/OVERHAUL.md): audit, design, proof plan, benchmarks, phases
- [`docs/PROGRESS.md`](docs/PROGRESS.md) and [`docs/DECISIONS.md`](docs/DECISIONS.md): where it stands and why
- [`docs/BLOG.md`](docs/BLOG.md): the write-ups this project produces

## License

MIT
