# flash_sale: overhaul plan

> **One-line pitch, once done:** a Go flash-sale engine that never oversells, proven by a linearizability checker running against real Redis and Postgres under fault injection, and measured at *N* reservations/s with a *M* ms P99 during a 50,000-user stampede.

> **Scope change, 2026-12-24:** the project is moving to a Tatkal railway booking engine with leg-based berths and sandbox payments. [`docs/RAIL.md`](RAIL.md) is the source of truth for phases 11 to 17 and replaces §3.1 to §3.4, §3.6, §5, §7, §9 and the Stripe line in §10 below. For the rail engine, the invariant is "no overlapping active allocation on a berth" instead of `sold + held <= total_stock`, and Redis no longer reserves anything.

This document records **what** we built in phases 1 to 10 and **why**. `prompt.md` says **how** to build it, phase by phase. `docs/BLOG.md` and `docs/CONTENT.md` turn the work into five posts.

**Contents**
1. [The story this project tells](#1-the-story-this-project-tells)
2. [Audit: where it stands today](#2-audit-where-it-stands-today)
3. [Design](#3-design)
4. [Proof](#4-proof)
5. [Benchmarks](#5-benchmarks)
6. [Add-ons (the top five)](#6-add-ons-the-top-five)
7. [Control room (web interface)](#7-control-room-web-interface)
8. [Engineering principles](#8-engineering-principles)
9. [Phases](#9-phases)
10. [Not doing, and why](#10-not-doing-and-why)
11. [Resume bullets and interview answers](#11-resume-bullets-and-interview-answers)

---

## 1. The story this project tells

Each line of a typical backend job description maps to something concrete you built, and to evidence someone can check.

| What employers ask for | What you did in this project | Evidence | Blog |
|---|---|---|---|
| **Design and build backend services and APIs that run in production** | A Go HTTP and WebSocket service with Redis and Postgres, an OpenAPI contract, auth, migrations, a container image and a live deployment | `api/openapi.yaml`, live URL, `Dockerfile` | 2 |
| **Make architecture decisions and own technical trade-offs** | Chose a Redis gate plus a Postgres invariant over row locks *after measuring both*; chose a sorted-set sweeper over keyspace events; chose to measure before sharding | `docs/DECISIONS.md`, baseline benchmark | 2, 5 |
| **Improve reliability through error handling, monitoring and graceful failure** | One state machine with idempotent transitions, compensations, a transactional outbox, load shedding, Prometheus/Grafana/OpenTelemetry, a failure-mode matrix | Failure matrix, Grafana dashboard, chaos panel | 3, 5 |
| **Take features from design documents through deployment** | Every feature starts as an entry in `docs/DECISIONS.md`, ships with a proof test, and is deployed by CI | Git history, decision log, CI | all |
| **Strong programming fundamentals** | Concurrency, atomicity, idempotency, state machines, linearizability, write ordering and failure handling, in plain Go with few abstractions | The code | 1, 4 |
| **Think about edge cases, failures and scale** | Found and fixed 7 overselling bugs; fault injection; a 50,000-user stampede; bot defence; hot-key analysis | Proof suite, `docs/BENCHMARKS.md` | 1, 4, 5 |

### The two-minute version you can say out loud

> "Flash sales are a concurrency problem with money attached: a thousand items, fifty thousand people, one second. I inherited a design that *claimed* zero overselling, audited it and found seven ways it oversold. One of them was the safety-net job itself, overwriting good data under load.
>
> I rebuilt it around one idea: **one state machine, enforced twice.** Redis runs every transition as a single atomic script, so it's fast. Postgres enforces `sold + held ≤ stock` with a constraint, so even if Redis is wrong, the database refuses to oversell.
>
> Then I proved it. A linearizability checker verifies thousands of concurrent operations against real Redis and Postgres while I inject network faults and kill the server mid-checkout. I benchmarked it against plain Postgres row locks to show what Redis actually buys. And I added the things real sales need: load shedding so latency stays flat under overload, a fair waiting room, and bot defence. There's a live demo where you can launch 10,000 bots, kill Redis mid-sale, and watch the oversold counter stay at zero."

---

## 2. Audit: where it stands today

*Audited 2026-12-16 at commit `4413eb8`.* The architecture is ambitious and the right shape, but the code has never run.

### 2.1 It does not build

| # | Problem | Where |
|---|---|---|
| B1 | `go.mod` requires an impossible version (`contrib/.../go-redis/v9 v0.49.0`) | `go.mod:16` |
| B2 | `otelchi v0.49.0` was never published under OpenTelemetry contrib; the maintained package is `github.com/riandyrn/otelchi` | `go.mod`, `internal/api/router.go:14` |
| B3 | No `go.sum` committed | repo root |
| B4 | Five compile errors once B1 to B3 are fixed: `string` used as `uuid.UUID` (×2), unused imports (×2), unused variable | `recovery/reconcile_startup.go:67`, `worker/reconciler.go:137`, `reservation/service.go:14`, `websocket/handler.go:6,61` |
| B5 | CI has failed on every run since the first commit | GitHub Actions |

### 2.2 "Zero overselling" is broken in seven places

| # | Bug | Where | Effect |
|---|---|---|---|
| C1 | When `Confirm` fails *after* `confirm.lua` ran, it calls `Release` (`INCR available`, `DECR reserved`). The reservation is still `reserved` in Postgres, so it can be released or expire **again** | `reservation/service.go:195,227,241,246` | Stock returned twice, so it oversells |
| C2 | Concurrent `Confirm`s both pass a plain `SELECT` status check; the `UPDATE` has no `AND status='reserved'` | `service.go:153,189` | Two orders for one item |
| C3 | `Confirm` racing the expiry handler: the item ends up both sold and released | `service.go`, `queue/expiry_handler.go` | Oversell |
| C4 | `release.lua` is unconditional; concurrent releases both `INCR` | `redis/scripts/release.lua`, `service.go:265` | Oversell |
| C5 | The reconciler reads Postgres, then blindly `SET`s Redis, overwriting reservations made in between | `worker/reconciler.go:127` | **The safety net oversells under load** |
| C6 | Idempotency is check-then-act | `service.go:52` | Duplicate holds |
| C7 | No per-user limit | `reserve.lua` | One client can hoard the whole stock |

### 2.3 It cannot complete a single purchase

- `reservations` has foreign keys to `users` and `sale_items`, but nothing ever creates either, so every insert fails.
- The README says reserve takes an `X-User-ID` header; the handler reads a JSON body. Documented status codes don't match the code.
- `orders.amount` is always `0` (`service.go:205`).
- Expiry uses Redis keyspace notifications (`expiry_handler.go:37,41`). These are lost on reconnect, double-processed by every replica, and need `CONFIG SET`, which managed Redis services block.

### 2.4 Security

- Identity is whatever the caller sends (`X-User-ID`, a query string, the body), so the per-user rate limit is per spoofable header.
- Anyone can confirm or release anyone's reservation, read anyone's WebSocket events, or create sales.
- Raw internal errors are returned to clients.

### 2.5 Unverified claims

The README publishes chaos and latency "results" for code that never compiled. The k6 test uses 100 million units of stock, so it never tests running out. **Phase 1 removes every unmeasured claim**, and numbers return only from `docs/BENCHMARKS.md`.

### 2.6 Dead weight to delete

`internal/streams` (unused), `internal/slo` (comments only), the Redis read replica (stale waitlist reads for no measured gain), `viper` (plain environment variables are enough).

---

## 3. Design

### 3.1 One state machine, enforced twice

```mermaid
stateDiagram-v2
    [*] --> RESERVED: reserve
    RESERVED --> CONFIRMED: confirm
    RESERVED --> RELEASED: release (owner)
    RESERVED --> EXPIRED: TTL passed
    CONFIRMED --> PAID: payment ok
    CONFIRMED --> FAILED: payment failed / timed out
    RELEASED --> [*]
    EXPIRED --> [*]
    PAID --> [*]
    FAILED --> [*]
```

Stock returns to the pool on exactly three edges: `RESERVED→RELEASED`, `RESERVED→EXPIRED` and `CONFIRMED→FAILED`. Each edge can fire **at most once per reservation**, by construction.

| Layer | Role | Mechanism |
|---|---|---|
| **Redis: the fast gate** | Admission at memory speed | Each reservation is a hash `{sale:<id>}:res:<rid>` holding `state`. Every transition is **one Lua script** that checks the current state and changes it in the same step. A second release or expiry finds the wrong state and does nothing. |
| **Postgres: the hard invariant** | Final word on what was sold | `sales.sold` and `sales.held` with `CHECK (sold + held <= total_stock)`. Every transition is a conditional `UPDATE … WHERE status = 'reserved' … RETURNING`. `UNIQUE(orders.reservation_id)`, and a partial unique index allowing one active reservation per user per sale. |

**If Redis is wrong, Postgres refuses.** That sentence is the core of the design. All keys for a sale share the hash tag `{sale:<id>}`, so they live on one node in Redis Cluster.

### 3.2 Write ordering and compensation

```mermaid
sequenceDiagram
    autonumber
    participant C as Client
    participant A as API
    participant R as Redis (gate)
    participant P as Postgres (truth)
    C->>A: POST /sales/{id}/reservations (Idempotency-Key)
    A->>R: reserve.lua: idempotency SET NX, per-user limit, available--, res hash = RESERVED, add to expiry zset
    R-->>A: ok / sold_out / limit / duplicate(rid)
    A->>P: BEGIN · UPDATE sales SET held = held+1 WHERE held+sold < total · INSERT reservation · INSERT outbox · COMMIT
    alt Postgres refuses or fails
        A->>R: compensate.lua(rid): RESERVED → RELEASED, available++ (runs at most once)
        A-->>C: 409 / 503
    else committed
        A-->>C: 201 {reservation_id, expires_at}
    end
```

- **Reserve:** Redis first (cheap rejection of the 49,000 who can't win), then Postgres. If Postgres fails, a compensation script reverses that specific reservation, at most once.
- **Confirm:** Postgres first, since its conditional update is the authority, then the Redis transition. If Redis is down, the outbox relay replays the transition.
- **Transactional outbox:** every state change writes an `outbox` row in the same transaction. A relay publishes it to WebSocket subscribers and the payment simulator. No lost or phantom events.

### 3.3 Expiry that survives restarts and replicas

The sorted set `{sale:<id>}:expiry` is scored by `expires_at`. Every replica runs a sweeper that calls `expire.lua`, which atomically **claims** due IDs (`ZRANGEBYSCORE` + `ZREM`) and applies `RESERVED → EXPIRED`. Nothing is lost on reconnect and nothing is processed twice. A Postgres backstop query catches anything Redis lost.

### 3.4 A reconciler that cannot make things worse

The reconciler computes expected values from Postgres, then applies them with `reconcile.lua`, a compare-and-set: if a reservation landed during the check, it aborts and retries. Every correction is logged as a metric and an alert. **Drift should be zero, and a non-zero value is investigated.**

### 3.5 Identity and API

- JWT bearer tokens; `POST /auth/demo-token` issues them for the demo. The user ID comes only from the token. An `admin` role is required for sale management and the control room.
- Ownership checks on every reservation action; WebSockets authenticated by token.
- Errors in RFC 9457 `application/problem+json`: `404` not found, `403` not yours, `409` sold out / limit / conflict, `410` expired, `429` rate limited, `503` shedding load.
- The contract lives in `api/openapi.yaml`, checked in CI.

### 3.6 Data model (the whole thing)

```mermaid
erDiagram
    SALES ||--o{ RESERVATIONS : holds
    RESERVATIONS ||--o| ORDERS : becomes
    SALES ||--o{ OUTBOX : emits
    SALES {
        uuid id PK
        text name
        int price_cents
        int total_stock
        int held
        int sold
        int per_user_limit
        timestamptz starts_at
        timestamptz ends_at
        text status
    }
    RESERVATIONS {
        uuid id PK
        uuid sale_id FK
        text user_id
        text status
        timestamptz expires_at
        text idempotency_key
    }
    ORDERS {
        uuid id PK
        uuid reservation_id FK "UNIQUE"
        int amount_cents
        text status
    }
    OUTBOX {
        bigint id PK
        uuid sale_id
        text event_type
        jsonb payload
        timestamptz published_at
    }
```

Plus the existing append-only `audit_log`. Money is stored as integer cents. Migrations run with `goose`, on startup and in CI.

---

## 4. Proof

Every guarantee links to the test that enforces it. `make verify` runs them all, and CI runs it on every push.

| Guarantee | Test |
|---|---|
| Never oversells | **Invariant stress test:** 5,000 goroutines run random reserve/confirm/release/expire/retry against real Redis and Postgres (testcontainers). After the system settles, assert `sold + held ≤ stock` in Postgres and that Redis matches Postgres. |
| Operations are linearizable | Record each operation's start, end and result; check the history with [Porcupine](https://github.com/anishathalye/porcupine). |
| Survives faults | [Toxiproxy](https://github.com/Shopify/toxiproxy) between the app and Redis/Postgres injects latency, resets and timeouts; the server is killed mid-confirm and restarted; then re-check invariants. |
| Retries are safe | Concurrent replays with the same `Idempotency-Key` produce exactly one effect. |
| Bad input can't crash it | `go test -fuzz` on request decoding. |

### Failure-mode matrix

| Failure | Behaviour | Proven by |
|---|---|---|
| Redis down | Reserve returns 503 fast; confirm and release still work via Postgres; the outbox replays to Redis on recovery | `TestRedisDown` |
| Postgres down | Reserve is compensated in Redis and returns 503; nothing is half-written | `TestPostgresDown` |
| API killed mid-confirm | On restart, Postgres holds the truth; the sweeper and reconciler converge Redis | `TestCrashMidConfirm` |
| Slow network | Timeouts and compensation; invariants hold | Toxiproxy suite |
| Duplicate request | Same response, one effect | `TestIdempotentReplay` |
| Overload | Excess requests shed with 503 and `Retry-After`; P99 for admitted requests stays flat | Load-shedding benchmark |

---

## 5. Benchmarks

Published in `docs/BENCHMARKS.md` with the hardware, versions, exact commands and raw k6 JSON. **Only these numbers appear anywhere else.**

1. **Stampede:** 1,000 units, 50,000 virtual users at the same instant. Report time to sell out, P50/P95/P99, rejections by reason, oversold (must be 0) and fairness.
2. **Baselines (the trade-off story):** the same stampede against three implementations of one small interface: Postgres `SELECT … FOR UPDATE`; Postgres conditional `UPDATE`; Redis gate plus Postgres invariant. Plot throughput and P99 side by side.
3. **Sustained:** 10 minutes of mixed traffic, with no growth in goroutines or memory.
4. **Overload:** double the traffic past capacity, with and without load shedding (add-on 1).
5. **Hot key:** one stock key vs sharded keys (add-on 4), run only to decide whether sharding is worth it.

---

## 6. Add-ons (the top five)

Each add-on is the **smallest version that tells a real story**, comes with a proof and a number, and cuts something if it can't.

### Add-on 1: load shedding and backpressure *(reliability)*
- **Smallest version:** a concurrency limiter in front of `reserve`. When in-flight requests exceed the limit, return `503` with `Retry-After` immediately. The limit adapts with AIMD (additive increase, multiplicative decrease) based on observed latency.
- **Proof:** a test where overload produces shed requests, never timeouts.
- **Number:** a chart of admitted-request P99 with and without shedding at 2× capacity.
- **Story:** "Under overload, a fast 'no' beats a slow 'maybe'."

### Add-on 2: waiting room *(fairness at sale start)*
- **Smallest version:** before `starts_at`, clients join a Redis sorted-set queue scored by arrival. At start, an admitter releases batches at a fixed rate by issuing short-lived HMAC-signed admission tokens; `reserve` requires a valid token. This replaces nothing: the existing waitlist still backfills after sell-out.
- **Proof:** a fairness test checking that admission order matches arrival order within each batch.
- **Number:** out-of-order admissions (%), and peak load on `reserve` with and without the room.
- **Story:** "Turn a thundering herd into a steady stream."

### Add-on 3: bot and scalper defence *(abuse)*
- **Smallest version:** (a) a hashcash proof-of-work challenge issued with the admission token, whose difficulty rises with load; (b) per-account and per-IP velocity limits on reservations. No fingerprinting, no machine learning.
- **Proof:** a simulated bot fleet in the stampede gets a lower success share than humans.
- **Number:** bot success rate vs human success rate.
- **Story:** "Make cheating expensive without punishing real users."

### Add-on 4: hot-key sharding *(scale, measure first)*
- **Smallest version:** split one sale's `available` counter across N sub-counters under the same hash tag; reserve picks one at random and moves to another when empty. **Build it only if benchmark 5 shows the single key is the bottleneck.** If it isn't, record that in `docs/DECISIONS.md` and skip it. That's a good story too.
- **Proof:** the invariant suite passes with N=16.
- **Number:** throughput at N=1 vs N=16.
- **Story:** "I measured before I optimized."

### Add-on 5: payment saga *(edge cases)*
- **Smallest version:** an in-process payment simulator with configurable failure rate, latency and **duplicate or out-of-order webhooks**. Confirm creates the order; the webhook moves it to `PAID` or `FAILED`; `FAILED` returns stock exactly once; an unanswered payment times out to `FAILED`.
- **Proof:** a webhook chaos test (duplicates, reordering, late arrivals) keeps invariants intact.
- **Number:** none needed; this one is about correctness.
- **Story:** "Webhooks arrive twice, late or out of order, and the money still adds up."

---

## 7. Control room (web interface)

A web interface that makes the backend's guarantees **visible**. It is not a shop front. It's one page served by the Go binary, built last, and reads the same metrics as the benchmarks.

```
┌──────────────────────────────────────────────────────────────────────────┐
│  flash-sale · control room                        sale: Sneakers (live)  │
├───────────────────────────────┬──────────────────────────────────────────┤
│  STOREFRONT                   │  COUNTERS                                │
│  Sneakers · ₹4,999            │   SOLD 812   HELD 143   AVAILABLE 45     │
│  starts in 00:00:12           │   OVERSOLD 0          DRIFT 0            │
│  stock ▓▓▓▓▓▓▓░░░ 45 left     │   shed 3.1%   bots blocked 18,240        │
│  [ Join queue ] → [ Reserve ] │                                          │
│  hold: 09:41 left · pos #213  │                                          │
├───────────────────────────────┴──────────────────────────────────────────┤
│  STAMPEDE                                                                │
│  bots [ 10,000 ]  stock [ 1,000 ]  bad actors [ 20% ]   [ ▶ Launch ]     │
│  ── stock remaining ──────╲________          ── P50 / P99 latency ──     │
│  ── reservations/s ─────╱‾‾‾╲_____           ── rejections by reason ──  │
├──────────────────────────────────────────────────────────────────────────┤
│  CHAOS   [ Kill Redis ] [ +200ms Postgres ] [ Crash API ] [ Reset ]      │
│  ▲ every chaos action is drawn as a marker on the charts above           │
└──────────────────────────────────────────────────────────────────────────┘
```

| Panel | Shows | Backed by |
|---|---|---|
| Storefront | The real user flow: queue, token, reserve, hold timer, confirm | Public API |
| Counters | Sold, held, available, **oversold**, **drift**, shed rate, bots blocked | Postgres invariant query, reconciler metric, Prometheus |
| Stampede | Bot simulator (server-side) and live charts | `/admin/stream` WebSocket, one snapshot per second |
| Chaos | Fault toggles, marked on the charts | Toxiproxy API (admin only) |

**Build rules:** plain HTML with htmx and [uPlot](https://github.com/leeoniya/uPlot), embedded with `embed`, no JavaScript build step. Admin actions require the `admin` role. On the public demo, chaos is rate-limited and the environment resets automatically after each run. **The UI never computes a number itself; it only displays what the backend reports.**

---

## 8. Engineering principles

These are the guardrails behind every phase in `prompt.md`.

1. **Correctness first, then proof, then speed, then features.**
2. **Plain Go:** standard library first; `chi`, `pgx`, `go-redis`, `goose` and `testify` are enough. No ORM, no dependency-injection framework, no generic repository layer.
3. **Few abstractions:** add an interface only when two real implementations exist (the benchmark baselines are the one case). Packages are named after domain concepts (`reservation`, `expiry`), not layers.
4. **Every transition is atomic and idempotent,** and every state change can be explained with the state diagram in §3.1.
5. **No claim without a test or a number.** README numbers come only from `docs/BENCHMARKS.md`.
6. **Delete before adding:** code that doesn't serve the story goes.
7. **Explainable:** if a design can't be explained in two sentences and one diagram, simplify it.

---

## 9. Phases

`prompt.md` has one prompt per phase. Each phase ends with green tests, updated docs and a blog field note.

| # | Phase | Outcome | Effort |
|---|---|---|---|
| 1 | Honest and green | Builds, CI green, unverified claims removed, dead code deleted | 0.5 day |
| 2 | Data model and Postgres invariant | Schema from §3.6, goose migrations, constraints that refuse oversells | 1 day |
| 3 | Redis gate and the reserve/confirm/release flow | §3.1 and §3.2 working end to end; C1, C2, C4, C6, C7 fixed | 2 days |
| 4 | Expiry, reconciler, outbox, payment saga | §3.3, §3.4, add-on 5; C3 and C5 fixed | 2 days |
| 5 | Identity and API contract | §3.5: JWT, ownership, problem+json, OpenAPI | 1 day |
| 6 | Proof suite | §4: invariant stress, Porcupine, Toxiproxy, failure matrix | 3 days |
| 7 | Benchmarks | §5 items 1 to 3, `docs/BENCHMARKS.md` | 2 days |
| 8 | Reliability add-ons | Add-on 1 (shedding), add-on 4 (only if measured to matter) | 1.5 days |
| 9 | Fairness and abuse add-ons | Add-on 2 (waiting room), add-on 3 (bot defence) | 2 days |
| 10 | Control room, deploy, polish | §7 UI, Dockerfile, live deploy, README, `DESIGN.md` | 3 days |

**One week only?** Phases 1 to 3, the invariant test from 6, the baselines from 7, and the README. That alone is a strong project.

---

## 10. Not doing, and why

| Idea | Why not |
|---|---|
| Multi-region stock with borrowing | Great topic, but it doubles the system. Revisit only after phase 10. |
| Custom WAL-backed store in place of Redis | Same reason; Redis Lua already makes the point. |
| Kafka, Debezium or other microservices | The outbox and in-process relay tell the same story with a fraction of the moving parts. |
| Real Stripe integration (superseded: the owner approved Razorpay Test Mode on 2026-12-24, see `docs/RAIL.md` §8) | Needs an external account; the simulator tests *more* edge cases (duplicates, reordering) deterministically. |
| Kubernetes and Helm | Docker Compose plus one free deploy is enough to show the deployment story. |
| Multi-tenancy, analytics, SDKs, gRPC | Features that widen the project without deepening the story. |
| React frontend | The UI is a window onto the backend, not a product. **Changed on 2026-12-25:** approved for the new pages (D-098). |

---

## 11. Resume bullets and interview answers

Fill the blanks **only** from `docs/BENCHMARKS.md`.

- Built a Go flash-sale engine that **never oversells**, using a two-layer guarantee: atomic Redis Lua state transitions and a Postgres `sold + held ≤ stock` constraint. Verified **linearizable** with Porcupine under Toxiproxy fault injection.
- Sustained **__ reservations/s at __ ms P99** in a 50,000-user stampede on 1,000 units, **__× the throughput** of a `SELECT … FOR UPDATE` baseline with identical correctness.
- Kept admitted-request P99 at **__ ms under 2× overload** with adaptive load shedding; added a signed-token waiting room and proof-of-work bot defence that cut bot success from **__%** to **__%**.
- Found and fixed 7 overselling bugs, including a reconciler that corrupted stock under load; replaced lossy keyspace-event expiry with a restart-safe sorted-set sweeper and a transactional outbox.

| They ask | You answer with |
|---|---|
| "Why not just lock the row?" | The baseline chart (§5.2) |
| "What if Redis and Postgres disagree?" | Postgres enforces the invariant; the reconciler only compare-and-sets (§3.4) |
| "How do you *know* it doesn't oversell?" | Porcupine, fault injection, the CI badge (§4) |
| "What happens if it crashes mid-checkout?" | The failure-mode matrix (§4) |
| "Tell me about a hard bug." | C5: the safety net that oversold (Blog 1) |
| "How does it behave past capacity?" | The load-shedding chart (add-on 1) |
