# flash-sale

[![CI](https://github.com/Siddhesh-source/flash_sale/actions/workflows/ci.yml/badge.svg)](https://github.com/Siddhesh-source/flash_sale/actions/workflows/ci.yml)
[![Proof suite](https://github.com/Siddhesh-source/flash_sale/actions/workflows/ci.yml/badge.svg?event=push)](https://github.com/Siddhesh-source/flash_sale/actions/workflows/ci.yml)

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
| Reserve, confirm, release (HTTP) | ✅ Redis state transitions plus idempotent Postgres transitions; real Redis/Postgres regression tests |
| Expiry, reconciliation | ✅ Replica-safe expiry claims, Postgres backstop, CAS reconciliation, transactional outbox and payment saga |
| Auth and API contract | ✅ HS256 bearer JWTs, ownership checks, RFC 9457 errors, rate limits and `api/openapi.yaml` |
| Proof suite | ✅ 5,000-client invariant stress, expiry/reconciliation races, failure matrix, Porcupine history checking, Lua mutation sentinel and decoder fuzzers |
| Benchmarks | ✅ Hosted three-run stampede and reserve-path baselines; results and commands are in `docs/BENCHMARKS.md` |

## Getting started

**Prerequisites:** Go (see `go.mod`), Docker.

```bash
cp .env.example .env     # the Makefile loads it
make infra-up            # Redis, Postgres, Jaeger, Prometheus, Grafana
make run                 # API on http://localhost:8080 (run from the repo root)
```

`GET /healthz` returns `503` while startup reconciliation runs, then `200`.

### Try the railway engine

This is a separate server for the new engine. It sells berths on a fictional train, leg by leg.

```bash
make infra-up
export DATABASE_URL='postgres://user:pass@localhost:5432/flashsale?sslmode=disable'
export SESSION_SECRET=$(openssl rand -hex 32)
export FAKEPAY_URL=http://127.0.0.1:8091 DEMO_PROVIDER=fakepay
export FAKEPAY_KEY_SECRET=$(openssl rand -hex 16) FAKEPAY_WEBHOOK_SECRET=$(openssl rand -hex 16)
make run-fakepay &       # a pretend payment provider
make run-rail            # page and API on http://localhost:8080
make rush                # 1,000 simulated clients; fails if a berth is sold twice
```

Open the page, join the queue, enter the simulated code, hold a berth and pay. No real money moves. [`docs/PAYMENTS.md`](docs/PAYMENTS.md) shows how to make payments go wrong, and how to use Razorpay Test Mode. The API is described in [`api/rail.yaml`](api/rail.yaml). Metrics are on `127.0.0.1:9091`, not on the public port.

### Create, reserve and confirm with curl

Create a sale whose window is open, activate it, reserve one unit, then confirm the returned reservation:

```bash
ADMIN_TOKEN=$(curl -s -X POST http://localhost:8080/auth/demo-token -H 'Content-Type: application/json' -d '{"name":"admin"}' | jq -r .token)
USER_TOKEN=$(curl -s -X POST http://localhost:8080/auth/demo-token -H 'Content-Type: application/json' -d '{"name":"demo-user"}' | jq -r .token)
SALE=$(curl -s -X POST http://localhost:8080/api/sales -H "Authorization: Bearer $ADMIN_TOKEN" -H 'Content-Type: application/json' -d '{"name":"Demo","price_cents":4999,"total_stock":1,"start_time":"2026-01-01T00:00:00Z","end_time":"2030-01-01T00:00:00Z"}')
SALE_ID=$(printf '%s' "$SALE" | jq -r .id)
curl -i -X PATCH "http://localhost:8080/api/sales/$SALE_ID/status" -H "Authorization: Bearer $ADMIN_TOKEN" -H 'Content-Type: application/json' -d '{"status":"active"}'
RESERVATION=$(curl -s -X POST "http://localhost:8080/api/sales/$SALE_ID/reservations" -H "Authorization: Bearer $USER_TOKEN" -H 'Idempotency-Key: demo-1')
RESERVATION_ID=$(printf '%s' "$RESERVATION" | jq -r .id)
curl -i -X POST "http://localhost:8080/api/reservations/$RESERVATION_ID/confirm" -H "Authorization: Bearer $USER_TOKEN"
```

The demo-token endpoint is intentionally simple; production deployments should replace it with a real identity provider.

### Frontend staging on GitHub Pages

Every push to `main` publishes the current storefront to [`https://siddhesh-source.github.io/flash_sale/`](https://siddhesh-source.github.io/flash_sale/). Pages is a static preview: it renders the storefront shell and honest unavailable-state handling, but it does not run the Go API. To connect a deployed API for a live sale, open the page with `?sale=<SALE_ID>&api=<API_ORIGIN>`.

| Service | URL |
|---|---|
| API | http://localhost:8080 |
| Grafana | http://localhost:3000 (`admin` / `admin`) |
| Prometheus | http://localhost:9090 |
| Jaeger | http://localhost:16686 |

## API

The complete route contract is in [`api/openapi.yaml`](api/openapi.yaml). Protected routes use `Authorization: Bearer <JWT>`; the `admin` demo name is required for sale management.

| Method and path | Body / query | Success |
|---|---|---|
| `POST /auth/demo-token` | `{"name"}` | `201` JWT (`admin` gets the admin role) |
| `POST /api/sales` | `{"name", "price_cents", "total_stock", "start_time", "end_time"}` | `201` sale; admin JWT |
| `GET /api/sales/{id}` | | `200` sale with `stats` (`available`, `reserved`, `total`) |
| `PATCH /api/sales/{id}/status` | `{"status"}` | `204` |
| `POST /api/sales/{id}/reservations` | Bearer JWT and optional `Idempotency-Key` | `201`; `401`, `409`, `429` on failure |
| `POST /api/reservations/{id}/confirm` | Bearer JWT; owner only | `200`; `401`, `403`, `409`, `410` on failure |
| `GET /api/reservations/{id}` | Bearer JWT; owner only | `200`; `401`, `403`, `404` on failure |
| `DELETE /api/reservations/{id}` | Bearer JWT; owner only | `204`; `401`, `403`, `409`, `410` on failure |
| `POST /api/sales/{id}/waitlist` | Bearer JWT | `201`; `409` if stock is available or already queued |
| `GET /api/sales/{id}/waitlist/position` | Bearer JWT | `200` `{"position"}` |
| `DELETE /api/sales/{id}/waitlist` | Bearer JWT | `204` |
| `GET /ws/sales/{id}` | Bearer JWT or `access_token` query parameter | WebSocket events |
| `GET /healthz`, `GET /metrics` | | health; Prometheus metrics |

### Operator control room

The Go server serves `/admin`; operators sign in with the `admin` demo identity and can load a sale snapshot. `GET /admin/stream?sale_id=<SALE_ID>` is admin-only and returns the current sale, inventory stats and service health. Queue, bot, reconciliation and payment signals stay explicitly unavailable until their backend producers are connected.

The static UI can also be deployed to Vercel with the checked-in `vercel.json`. It is a frontend preview only; the Go API remains the source for live sale data.

## Configuration

Phase 4 reliability is now implemented: replicas poll an atomic Redis expiry claim, Postgres backstops missed expiries, reconciliation uses compare-and-set, and the transactional outbox relays events at least once. The payment simulator accepts `PAYMENT_LATENCY_MILLISECONDS`, `PAYMENT_TIMEOUT_MILLISECONDS`, `PAYMENT_FAILURE_RATE`, `PAYMENT_DUPLICATE_RATE`, and `PAYMENT_OUT_OF_ORDER_RATE`.

Environment variables (defaults in brackets):

| Variable | Purpose |
|---|---|
| `REDIS_URL` [`redis://localhost:6379`] | Redis connection |
| `DATABASE_URL` [`postgres://user:pass@localhost:5432/flashsale?sslmode=disable`] | Postgres connection |
| `JWT_SECRET` | HS256 signing secret; required at startup |
| `SERVER_PORT` [`8080`] | HTTP port |
| `RESERVATION_TTL_SECONDS` [`600`] | How long a hold lasts |
| `RATE_LIMIT_CAPACITY` [`10`], `RATE_LIMIT_RATE_PER_SEC` [`2`] | Per-caller token bucket |
| `RECONCILIATION_INTERVAL_SECONDS` [`60`] | Redis/Postgres reconciliation interval |
| `EXPIRY_SWEEP_INTERVAL_SECONDS` [`1`] | Expiry sweep interval |
| `OUTBOX_INTERVAL_MILLISECONDS` [`100`] | Outbox relay interval |
| `OTLP_ENDPOINT` [`localhost:4317`], `APP_ENV` [`development`] | Tracing |
| `TEST_DATABASE_URL`, `TEST_REDIS_URL` (tests only) | Postgres and Redis for integration tests; they skip when either is unset |

## Development

```bash
make build              # compile to bin/
make test               # tests with the race detector (store tests need TEST_DATABASE_URL)
make test-integration   # tests against live Redis and Postgres (make infra-up first)
make test-chaos         # chaos tests via testcontainers (Docker)
make verify             # complete build, vet, test, proof and lint gate
make fuzz               # request decoder fuzzers
make lint               # golangci-lint
make vet                # go vet, including tagged test files
```

Integration and chaos tests are behind build tags because they exercise the flows being rebuilt; they're replaced by the proof suite in [phase 6](docs/OVERHAUL.md#4-proof).

```
cmd/server/      entry point and wiring
internal/        api, reservation, inventory, waitlist, queue (expiry), worker (reconciler),
                 recovery, redis (client + Lua scripts), ratelimit, websocket, events,
                 store (Postgres state transitions), booking (rail engine),
                 audit, metrics, telemetry, config, models
migrations/      SQL schema (goose, embedded and applied on startup)
chaos/           chaos tests (build tag: chaos)
k6/              load-test scripts
grafana/         dashboards and provisioning
docs/            plan, progress, decisions, blog drafts
```

## Documentation

- [`docs/RAIL.md`](docs/RAIL.md): scope for the railway booking engine. It can hold berths, take a simulated payment and issue a ticket; the waitlist comes next. See [Try the railway engine](#try-the-railway-engine)
- [`docs/OVERHAUL.md`](docs/OVERHAUL.md): audit, design, proof plan, benchmarks, phases
- [`docs/PROGRESS.md`](docs/PROGRESS.md) and [`docs/DECISIONS.md`](docs/DECISIONS.md): where it stands and why
- [`docs/BLOG.md`](docs/BLOG.md): the write-ups this project produces

## License

MIT
