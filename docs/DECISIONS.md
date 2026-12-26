# Decisions

One entry per decision, newest last. Each entry says what was decided, the options considered, and why, in a few lines. These entries become the architecture-decision sections of the README and the blog.

**Template**

```
## D-NNN: <decision as a short sentence>
Date: YYYY-MM-DD · Phase: N · Status: accepted | superseded by D-MMM
Context: what forced a choice.
Options: A, B, C (one line each).
Decision: the choice.
Why: the deciding reasons, with a number or test if there is one.
Consequences: what this costs or rules out.
```

---

## D-001: Postgres enforces the stock invariant; Redis is only a fast gate
Date: 2026-12-16 · Phase: 0 · Status: accepted
Context: the audit found seven overselling bugs, all from treating Redis counters as the truth.
Options: (A) Redis as truth with better scripts; (B) Postgres only; (C) Redis gate plus Postgres `CHECK (held + sold <= total_stock)`.
Decision: C.
Why: Redis rejects most of the stampede at memory speed; Postgres guarantees correctness even if Redis is wrong. Option B is measured against C in phase 7 to confirm the trade-off.
Consequences: two stores and a compensation path to test.

## D-002: One state machine; every transition at most once
Date: 2026-12-16 · Phase: 0 · Status: accepted
Context: four bugs (C1, C3, C4, C5) returned stock without checking it was still held.
Decision: per-reservation state in Redis (hash) and Postgres (status column). Each transition is one Lua script or one conditional `UPDATE … WHERE status = 'reserved' RETURNING`.
Why: makes double-return impossible by construction, not by careful ordering.

## D-003: Expiry by sorted-set sweeper, not keyspace notifications
Date: 2026-12-16 · Phase: 0 · Status: accepted
Context: keyspace events are lost on reconnect, delivered to every replica, and need `CONFIG SET`, which managed Redis services block.
Decision: a sorted set scored by deadline; `expire.lua` claims and transitions atomically; a Postgres backstop catches anything Redis lost.
Consequences: expiry precision equals the sweep interval (target: 1 s).

## D-004: Reconciler uses compare-and-set and reports drift
Date: 2026-12-16 · Phase: 0 · Status: accepted
Context: the old reconciler's blind `SET` overwrote live reservations (C5).
Decision: compute expected counts, apply with a compare-and-set Lua script, retry if values moved; export drift as a metric.

## D-005: Keep the stack small
Date: 2026-12-16 · Phase: 0 · Status: accepted
Decision: remove viper, the Redis read replica, `internal/streams` and `internal/slo`. No Kafka, Kubernetes, real Stripe, gRPC or React (see `docs/OVERHAUL.md` §10).
Why: each adds moving parts without deepening the story; the outbox and simulator cover the same ground.

## D-006: Five add-ons, each in its smallest provable form
Date: 2026-12-16 · Phase: 0 · Status: accepted
Decision: load shedding, waiting room, bot defence, hot-key sharding (only if measured to matter), payment saga. Multi-region and a custom WAL store are deferred.
Why: each has a test, a number and a one-line story; the deferred ones double the system.

## D-007: The web UI is a control room, not a shop
Date: 2026-12-16 · Phase: 0 · Status: accepted
Decision: one embedded page (htmx + uPlot, no build step) showing counters, a stampede and chaos controls. It displays backend numbers only.
Why: it makes the guarantees visible in a 20-second GIF and a live interview demo, without turning a backend project into a frontend one.

## D-008: Configuration from environment variables only
Date: 2026-12-16 · Phase: 1 · Status: accepted
Context: viper read an optional `.env` plus the environment; it was the only reason for the dependency.
Decision: a typed `Config` read with `os.LookupEnv`, validated at startup (all problems reported at once with `errors.Join`). `make` loads `.env` for local runs.
Why: one small file anyone can read; a bad value stops the service at boot instead of under load.

## D-009: Tests that target the old flow live behind build tags
Date: 2026-12-16 · Phase: 1 · Status: accepted
Context: six storage tests and the chaos suite exercise the reserve/confirm flow that the audit showed cannot succeed (missing users/items) and oversells.
Options: (A) leave them failing in CI; (B) delete them; (C) tag them `integration` / `chaos`, keep them compiling (vetted in CI), and replace them in phases 3 and 6.
Decision: C.
Why: CI stays meaningful (green means "what we claim works, works") without throwing away test scaffolding we'll reuse.

## D-010: One root context for the process lifetime
Date: 2026-12-16 · Phase: 1 · Status: accepted
Context: every worker started with `context.Background()`, so shutdown stopped only the HTTP server; the hub goroutine leaked (caught by goleak).
Decision: `signal.NotifyContext` in `run()`; every goroutine takes that context; `main` only reports `run()`'s error so deferred cleanup always runs.

## D-011: golangci-lint v2 with the standard set plus a few cheap linters
Date: 2026-12-16 · Phase: 1 · Status: accepted
Decision: `standard` (errcheck, govet, ineffassign, staticcheck, unused) + bodyclose, errorlint, misspell, unconvert; gofmt and goimports as formatters; the `std-error-handling` exclusion preset. Response-write errors are ignored explicitly (`_ =`) with a comment; side-effect errors are logged.
Why: catches real bugs (it found 31 ignored errors, several on the overselling path) without style noise.

## D-012: The WebSocket hub is a single-owner goroutine with one ordered op channel
Date: 2026-12-16 · Phase: 1 · Status: accepted
Context: the hub mixed a mutex with four channels. CI's race detector found unlocked map reads; review found a send-on-closed-channel panic, a double close, and an unregister that could overtake its register (Go's `select` picks among ready channels at random).
Options: (A) more locking around the maps and channels; (B) one goroutine owns all state; every caller submits an operation on a single FIFO channel.
Decision: B. Only `Run` touches the maps and only `Run` sends to or closes a client's channel; removal is idempotent; `submit` gives up once `Run` has stopped.
Why: there is nothing to lock and ordering follows from the single FIFO channel, so the hub is easier to explain than to get wrong.

## D-013: Each Postgres transition is one statement
Date: 2026-12-16 · Phase: 2 · Status: accepted
Context: a transition changes a reservation and the sale's counters; doing that in application code needs a transaction and careful error paths.
Decision: one SQL statement per transition, using data-modifying CTEs (`WITH r AS (UPDATE reservations … WHERE status = 'reserved' RETURNING …) UPDATE sales …`). If any part fails, all of it fails. "Already done" shows up as zero rows.
Why: atomic without explicit transactions, idempotent by the `WHERE status = 'reserved'` guard, and each one reads as a single sentence.

## D-014: One active reservation per user per sale, enforced by an index
Date: 2026-12-16 · Phase: 2 · Status: accepted
Context: the plan had a `per_user_limit` column, but an index can't read another table and only a limit of 1 was ever planned.
Decision: no `per_user_limit` column; a partial unique index on `(sale_id, user_id) WHERE status IN ('reserved', 'confirmed')`.
Why: the rule that exists is enforced by the database; a configurable limit can come back if a real need appears.

## D-015: Store tests use a real Postgres from TEST_DATABASE_URL
Date: 2026-12-16 · Phase: 2 · Status: accepted
Options: (A) testcontainers in every test run; (B) a database given by `TEST_DATABASE_URL`, skipped when unset; CI provides it as a service container.
Decision: B.
Why: no Docker needed to run them locally, fast, and CI always runs them. Testcontainers stays for the fault-injection suite, where the test must control the containers.

## D-016: Reserve in Redis first and confirm in Postgres first
Date: 2026-12-16 · Phase: 3 · Status: accepted
Context: reserve needs cheap admission, while Postgres owns the final stock invariant.
Options: Redis first for both transitions; Postgres first for both; Redis first for reserve with compensation and Postgres first for confirm.
Decision: C.
Why: a failed hold can be reversed by one reservation-specific compensation script; a failed confirm must not return stock while Postgres still says the hold is reserved.
Consequences: confirm can temporarily leave Redis stale when Redis fails, so phase 4 reconciliation must repair it.

## D-017: Keep reservation identity and limits inside the Redis reserve script
Date: 2026-12-16 · Phase: 3 · Status: accepted
Context: Go check-then-act logic caused duplicate holds and allowed one user to take all stock.
Options: Go checks; Postgres-only checks; one Lua admission script with idempotency and a per-user set.
Decision: C.
Why: the check and counter mutation are one Redis operation, and every transition is keyed to the reservation hash.
Consequences: Redis is a gate, not the source of truth; Postgres still rejects an invalid hold.

## D-018: Poll expiry with one Redis claim script per sale
Date: 2026-12-16 · Phase: 4 · Status: accepted
Decision: each replica periodically calls `expire.lua`, which claims due IDs with `ZRANGEBYSCORE` and `ZREM` and changes each live Redis reservation once; Postgres remains the backstop.
Why: keyspace notifications are best-effort and would make expiry depend on one subscriber. A sorted-set claim is deterministic, idempotent and safe with concurrent sweepers.

## D-019: Reconcile counters with compare-and-set
Date: 2026-12-16 · Phase: 4 · Status: accepted
Decision: compute expected available and reserved counts from Postgres, then let `reconcile.lua` write them only when the observed Redis counters have not moved.
Why: blind `SET` can erase a reservation admitted between the read and correction. A failed compare-and-set is retried instead of overwriting live work.

## D-020: Outbox delivery is at least once
Date: 2026-12-16 · Phase: 4 · Status: accepted
Decision: every state transition inserts its event in the same SQL statement; the relay publishes before marking the row published, so a crash can duplicate delivery but cannot lose the event.
Why: durable truth and idempotent consumers are safer than pretending Redis pub/sub is a transaction coordinator. Payment settlement uses conditional state transitions, making duplicate and out-of-order webhooks harmless.

## D-021: Treat payment timeout as a failed webhook
Date: 2026-12-16 · Phase: 4 · Status: accepted
Decision: the in-process simulator marks a payment failed when configured latency exceeds `PAYMENT_TIMEOUT_MILLISECONDS`; the same `confirmed -> failed` transition decrements sold stock once.
Why: timeout is a payment outcome, not a second inventory path. Reusing the guarded transition keeps timeout, failure, duplicates and out-of-order delivery on one idempotent rule.

## D-022: Use short-lived HS256 demo tokens for the API identity boundary
Date: 2026-12-16 · Phase: 5 · Status: accepted
Decision: the demo endpoint issues a 24-hour HS256 JWT signed by `JWT_SECRET`; the exact name `admin` receives the administrator role, and every other name receives the user role.
Why: it removes spoofable caller identity from every route while keeping local setup small. A real identity provider, key rotation and refresh tokens remain later work.

## D-023: Map domain errors to RFC 9457 at the HTTP edge
Date: 2026-12-16 · Phase: 5 · Status: accepted
Decision: handlers pass typed errors to one problem writer, which emits `application/problem+json` and stable status codes; handlers never send raw error strings.
Why: clients can depend on status and problem shape without receiving database or implementation details.

## D-024: Keep the API route contract checked in
Date: 2026-12-16 · Phase: 5 · Status: accepted
Decision: `api/openapi.yaml` is the handwritten contract and a CI test checks that every registered route has a path entry.
Why: a small dependency-free check catches the most damaging documentation drift without introducing a code-generation toolchain.

## D-025: Make the proof suite a tagged, service-backed gate
Date: 2026-12-16 · Phase: 6 · Status: accepted
Decision: keep the expensive invariant, failure-matrix and linearizability tests behind the `proof` build tag; CI supplies real Redis/Postgres services, while `PROOF_TESTCONTAINERS=1` provisions isolated containers for local runs.
Why: the tests exercise the real state machine without forcing Docker onto every unit-test invocation or workstation.

## D-026: Treat proof failures as artifacts, not just assertions
Date: 2026-12-16 · Phase: 6 · Status: accepted
Decision: a failed Porcupine history writes a self-contained HTML visualization in the test temporary directory, and the Lua mutation sentinel explicitly exercises the guarded invalid transition.
Why: a concurrent failure needs an inspectable history, while a mutation check demonstrates that the state guard is load-bearing.

## D-027: Keep benchmark implementations behind a benchmark build tag
Date: 2026-12-16 · Phase: 7 · Status: accepted
Decision: put the three reserve-path implementations in `benchmarks/` behind `-tags benchmark`, and keep the production interface limited to the benchmark package.
Why: the comparison needs one small shared reserve contract, but benchmark-only code should not enlarge the server binary or introduce abstractions into the request path.

## D-028: Publish methodology before measurements
Date: 2026-12-16 · Phase: 7 · Status: accepted
Decision: check in the exact k6 scenarios, baseline command and a pending result table; never fill performance numbers without three runs, host metadata and raw JSON.
Why: reproducibility is more valuable than an attractive but unverified throughput claim.

## D-029: Do not assume Redis wins a small reserve benchmark
Date: 2026-12-17 · Phase: 7 · Status: accepted
Decision: keep the hosted baseline result even though conditional Postgres was faster than Redis plus Postgres on this workload; do not add hot-key sharding or rewrite the production path from one benchmark.
Why: the benchmark is evidence about this machine and workload, not a universal ranking. The production path also measures correctness, expiry and outbox work that the tiny baseline deliberately excludes.

## D-030: Treat sustained telemetry as part of benchmark evidence
Date: 2026-12-17 · Phase: 7 · Status: accepted
Decision: run one ten-minute mixed workload at 2,000 offered iterations/s, sample goroutines and resident memory every 30 seconds, and retain the raw artifact with the k6 summary.
Why: a short stampede shows capacity but not whether resource usage keeps growing. The hosted run showed stable post-startup goroutines and resident memory alongside a passing final invariant check.

## D-031: Shed reserve work before it waits
Date: 2026-12-17 · Phase: 8 · Status: accepted
Decision: put an adaptive AIMD concurrency limiter immediately before the reserve handler. Fast requests add one slot; requests over the latency target halve the limit; excess callers receive `503` and `Retry-After: 1` without entering the service.
Why: the reserve path should fail fast under overload instead of consuming another database or Redis connection. The initial limit and latency target remain environment settings so the first overload benchmark can tune them without code changes.

## D-032: Defer hot-key sharding without Redis-isolated evidence
Date: 2026-12-17 · Phase: 8 · Status: accepted
Decision: do not split the Redis available counter yet. One production reserve key measured 2,833 ops/s; distributing work across 16 sale keys measured 3,809 ops/s, but that comparison also removes Postgres row contention.
Why: the 1.35x result proves contention exists somewhere in the combined path, not that Redis is the bottleneck. A Redis-isolated test is required before adding counter shards and their reconciliation complexity.

## D-033: Make queue admission explicit and cheap to verify
Date: 2026-12-17 · Phase: 9 · Status: accepted
Decision: keep the waiting room in Redis, admit users in FIFO batches of ten, sign five-minute sale/user tokens with the existing HMAC secret, and require a proof whose difficulty is derived from queue depth. Reservation requests also use separate account and IP token buckets.
Why: signed admission avoids server-side session state, FIFO is directly testable, and the two velocity keys stop one account or address from consuming the global request budget. Tokens are consumed atomically after a successful reserve so retries cannot reuse them.

## D-034: Serialize zero proof difficulty explicitly
Date: 2026-12-17 Â· Phase: 9 Â· Status: accepted
Decision: include `proof_difficulty: 0` in admission position responses instead of omitting the field, and refresh due admissions when a client polls its position.
Why: zero is a valid low-load proof requirement, not a missing value. Explicit serialization keeps clients from treating the challenge as incomplete, while the polling refresh makes admission visible even when a background tick is delayed.

## D-035: Gate product UI polish through five small reviews
Date: 2026-12-17 Â· Phase: 10 planning Â· Status: accepted
Decision: sequence the UI work as visual foundation, storefront, purchase flow, operator control room, and final polish. Use `/design-consultation`, `/design-html`, `/plan-design-review`, and `/design-review` at the named gates.
Why: a premium interface is a product decision, not a coat of CSS. Small sequential reviews prevent customer and operator surfaces from becoming one dense dashboard, while explicit typography, spacing, accessibility and anti-slop criteria keep the implementation calm and coherent.
## D-036: Sequence product delivery by user journey
Date: 2026-12-17 · Phase: 10 planning · Status: accepted

Decision: implement the product as four ordered surfaces—flagship storefront, premium purchase experience, sandbox payment settlement, and operator control room—while keeping the five design-quality reviews as gates.

Why: the public demo needs a coherent customer journey before operational tooling; sequencing prevents payment and admin complexity from leaking into the storefront.

## D-039: Keep Pages staging static and explicit
Date: 2026-12-17 · Phase: 10 · Status: accepted
Decision: deploy the storefront assets to GitHub Pages with an optional `api` query parameter for a separately hosted backend; never emulate sale data inside the static preview.
Why: Pages is a reliable public visual review surface, while backend truth must remain in the Go service. An honest unavailable state is safer than a polished but misleading inventory demo.

## D-040: Treat payment confirmation as a backend state
Date: 2026-12-17 · Phase: 10 · Status: accepted
Decision: after the confirm request, the UI stays in payment pending and polls the owner-checked reservation endpoint until the state is paid, failed or expired; the browser never renders confirmation from the initial response.
Why: the payment simulator and eventual webhook path are asynchronous. Keeping the reservation identity in local storage makes refresh and duplicate clicks recoverable without making a false promise to the customer.

## D-041: Give the storefront an authored event world
Date: 2026-12-17 · Phase: 10 · Status: accepted
Decision: anchor the public storefront on Asha Rao's fictional Mumbai homecoming, then add two restrained editorial cards for a film premiere and an intimate live recording. Keep the discovery layer separate from the single live sale.
Why: generic event filler makes a high-demand sale feel interchangeable. A small, clearly authored world gives the interface a place, a reason to care and a believable sense of demand without inventing a catalogue or coupling the UI to extra backend entities.

## D-042: Prefer programme typography over decorative event cards
Date: 2026-12-17 · Phase: 10 · Status: accepted
Decision: represent supporting events as a numbered programme list and make the flagship art a typographic stage mark. Do not use gradient tiles, initials or stock-like decorative illustrations for the storefront.
Why: those patterns made the page resemble a generated event template. Editorial sequencing, specific copy and a single strong mark create more personality with less visual noise and keep the live sale as the only obvious action.

## D-043: Keep discovery lightweight and separate from the sale engine
Date: 2026-12-17 · Phase: 10 · Status: accepted
Decision: add a city-first discovery surface with category filters, search, local editorial images and a frontend-only merch bag, while keeping `/event/{id}` as the live reservation boundary. Continue using embedded HTML, CSS and JavaScript instead of introducing Next.js, shadcn or a client build pipeline.
Why: District-style discovery benefits from a location, categories and a few strong event stories, but the flash-sale core needs a stable, low-dependency route. A framework would add build and deployment weight without improving this static discovery slice; the backend sale and payment states remain authoritative.

## D-044: Tell the demand story without fake inventory numbers
Date: 2026-12-17 · Phase: 10 · Status: accepted
Decision: place a high-demand callout inside the flagship event tile with the lines “The room is moving” and “Sold-through signal: Filling now”. Explain the limited first release in prose, but do not show a made-up percentage, countdown or live counter in the static discovery view.
Why: urgency should make the story clearer, not manufacture evidence. The live event route already owns truthful availability; the discovery surface can communicate demand as editorial context until it is wired to the sale endpoint.

## D-045: Make the sporting event the discovery lead
Date: 2026-12-17 · Phase: 10 · Status: accepted
Decision: lead the storefront with a fictional FIFA Fan Fest matchday screening and place Asha Rao's homecoming in the secondary event slot. Pair the sporting story with a complimentary scarf and sticker-sheet fan kit in the merch preview, clearly labelled as frontend-only.
Why: a major sporting night gives the high-demand story an immediate shared reason to gather, while the music event remains part of the programme rather than carrying every piece of urgency. The merch pairing makes the primary story feel complete without adding a commerce dependency or implying official FIFA affiliation.

## D-046: Use a football-specific crop and bounded feature geometry
Date: 2026-12-17 · Phase: 10 · Status: accepted
Decision: use a football-specific local image for the FIFA story and lay out the desktop feature as a fixed image column beside bounded event copy and demand context. On mobile, return to a single image-first stack with a controlled aspect ratio.
Why: the previous asset read as basketball and the stacked demand copy made the feature look vertically stretched. The new geometry keeps the image, title and sold-through signal readable at a glance without adding decorative framing.

## D-047: Keep the football story short and vertically composed
Date: 2026-12-17 · Area: storefront · Status: accepted
Decision: use a short, full-width football image followed by the event copy and demand callout. Bound the image with explicit aspect ratios and a maximum height at each responsive size.
Why: the feature should read as one calm story on a discovery page, not as a tall editorial panel. A bounded landscape source avoids overflow while preserving enough of the matchday image to identify the event.

## D-048: Keep photography in the event story, not the hero copy banner
Date: 2026-12-17 · Area: storefront · Status: accepted
Decision: remove the duplicate image from the discovery hero and keep the restored football photograph in the featured event card. The hero is now a full-width text-led banner with one clear action.
Why: Playwright review at 1440px showed the split hero stretching to the copy height while the image stayed as a shallow strip. Removing that competing frame fixes the geometry at both desktop and mobile widths without losing the image from the story.

## D-049: Keep the operator surface separate and honest
Date: 2026-12-17 · Area: control room · Status: accepted
Decision: add a separate `/admin` page with a small admin-token gate, sale snapshot loading, and a progressive signal table. Consume `/admin/stream` when it exists, but show an explicit disconnected state until that backend stream is available.
Why: operators need a focused surface without customer copy or decorative metric cards. The UI must not manufacture queue, drift, payment, bot, or health values when the backend does not provide them yet.

## D-050: Make the release pass prove absence as well as presence
Date: 2026-12-17 · Area: UI release · Status: accepted
Decision: add the smallest backend snapshot endpoint needed by the operator UI, keep unsupported signals null, and deploy the static surface through explicit Pages and Vercel routes. Treat keyboard focus, reduced motion and narrow-width screenshots as release checks.
Why: a premium surface is not finished when it looks right in one browser window. The release must show where data comes from, avoid false operational confidence, and keep the customer and operator routes deployable without a frontend build system.

## D-037: Anchor the storefront on one calm flagship event
Date: 2026-12-17 · Phase: 10 · Status: accepted
Decision: use one editorial flagship event, Night Signals, with IBM Plex Sans as the primary type family, IBM Plex Mono for aligned operational numbers, a light paper palette and terracotta action accent.
Why: one authored event gives the public demo a memorable hierarchy without a filler catalogue, while the restrained tokens make queue and reservation states trustworthy under pressure.

## D-038: Serve the storefront from the Go binary
Date: 2026-12-17 · Phase: 10 · Status: accepted
Decision: embed the first customer UI in the Go server and hydrate `/event/{id}` from the existing public sale endpoint instead of adding a frontend build system or a second service.
Why: the first storefront needs one deployable artifact, keeps live stock tied to backend truth, and avoids introducing a toolchain before the visual foundation has earned a larger application surface.
## D-051: Explain missing API wiring at the point of failure
Date: 2026-12-17 · Area: operator staging · Status: accepted
Decision: distinguish an unavailable API or static-preview 404 from invalid operator credentials in the admin login screen, and include the supported `?api=<API_ORIGIN>` recovery path.
Why: GitHub Pages serves the UI only. A generic identity error makes a deployment problem look like an authorization problem and sends the operator in the wrong direction.
## D-052: Treat static method failures as missing API wiring
Date: 2026-12-17 · Area: operator staging · Status: accepted
Decision: classify both 404 and 405 responses from the admin token endpoint as an unattached API on static deployments.
Why: Vercel's catch-all static route returns 405 for a POST that has no backend handler. The operator should see the topology problem, not a false credential failure.

## D-053: Move from a generic flash sale to Tatkal railway booking
Date: 2026-12-24 · Phase: 11 · Status: accepted; supersedes D-037, D-041, D-044 and D-045
Context: the event storefront hides the engine, and a single stock counter is a common problem.
Options: (A) keep the event store; (B) concert seat map; (C) vaccine slots; (D) Tatkal with leg-based berths.
Decision: D, with a fictional train and no railway branding.
Why: the rush is widely understood in India and already fits the queue, holds and bot defence. Legs add a real new correctness problem.
Consequences: new schema, scripts, proof model, benchmarks and UI. Existing benchmark numbers no longer describe the product.

## D-054: An exclusion constraint is the final word on berths
Date: 2026-12-24 · Phase: 11 · Status: constraint accepted, Redis bitmask superseded by D-058; supersedes the stock CHECK in D-001 for the rail engine
Context: a counter cannot tell whether two journeys overlap on one berth.
Options: (A) a counter per leg; (B) one row per berth and leg with a unique key; (C) one row per journey with a GiST exclusion constraint.
Decision: C, with a Redis bitmask per berth as the fast gate.
Why: A allows space that is spread over different berths. B works but writes one row per leg. C states the rule directly, and a PostgreSQL 18 probe accepted adjacent legs and rejected overlaps.
Consequences: needs `btree_gist`. Insert cost is unmeasured until phase 15. Fixed berths can fragment, which we measure.

## D-055: A berth is sold only when money is captured
Date: 2026-12-24 · Phase: 13 · Status: accepted
Context: the current engine counts stock as sold before payment.
Options: (A) sell, then undo on failure; (B) hold until capture.
Decision: B. Late money is refunded and never revives an ended booking.
Why: a ticket must mean paid, and one deadline is easier to reason about than undoing a sale.
Consequences: automatic refunds are a required feature.

## D-056: Use Razorpay Test Mode through one HTTP client
Date: 2026-12-24 · Phase: 13 · Status: accepted; the owner approved a payment sandbox
Context: the workflow needs a real sandbox, but tests need failures on demand.
Options: (A) Stripe; (B) Razorpay behind a provider interface with a simulator; (C) one Razorpay client whose base URL can point to a local fake server.
Decision: C.
Why: Razorpay fits INR and UPI. With C, tests run the same client, signature and webhook code as the sandbox.
Consequences: the fake must be kept honest with a manual sandbox checklist. Live keys are refused.

## D-057: Freed berths go to the waitlist before Redis learns about them
Date: 2026-12-24 · Phase: 14 · Status: superseded by D-058
Context: if Redis frees a berth first, a new buyer can take it ahead of someone who already paid to wait.
Options: (A) Redis first; (B) Postgres, then promotion, then Redis.
Decision: B. Expiry is claimed in Postgres.
Why: Redis keeps showing the berth as taken until the waitlist has been served. A crash only delays a sale.
Consequences: freed berths reappear slightly later; the delay has a target in `docs/RAIL.md` §14.

## D-058: One lock per run, and Redis never reserves
Date: 2026-12-24 · Phase: 11 · Status: accepted; supersedes D-001 for the rail engine, the bitmask in D-054, and D-057
Context: reviews found races in every path that changed the Redis berth map. A probe also showed the constraint alone deadlocks when several buyers want the same berths.
Options: (A) repair the Redis map with owners, versions and tombstones; (B) lock each berth; (C) lock the run in Postgres and keep only a read-only copy in Redis.
Decision: C.
Why: in a local PostgreSQL 18 probe with 32 clients, the constraint alone reached about 18 operations/s with about 64 deadlocks. A run lock with a fuller transaction reached about 980 with none. A run needs only hundreds of successful bookings. C also makes promotion, charting and event order simple.
Consequences: writes on one run do not scale past one writer. The copy exists only to refuse quickly and is dropped if phase 11 shows no benefit. "Enforced twice" now means application rules under a lock, plus database constraints.

## D-059: Live updates follow the run's revision
Date: 2026-12-24 · Phase: 11 · Status: accepted
Context: outbox IDs are assigned before commit, so their order can differ from what happened.
Options: (A) one elected relay that numbers events; (B) a revision raised under the run lock.
Decision: B.
Why: the lock already orders commits, so no election is needed, and a snapshot can be read with its exact revision.
Consequences: all changes to a run must go through the lock.

## D-060: Processing time decides late payments
Date: 2026-12-24 · Phase: 13 · Status: accepted; refines D-055
Context: "paid in time" could mean when the provider captured the money or when we processed it.
Options: (A) provider time; (B) processed while the booking is still held, with a hidden two-minute allowance.
Decision: B.
Why: it needs one check under one lock, and never takes back a berth already sold to someone else.
Consequences: a few people who paid in time by the provider's clock are refunded.

## D-061: Compare payments with the provider's records
Date: 2026-12-24 · Phase: 13 · Status: accepted
Context: a check over our own tables cannot see a payment we never recorded.
Options: (A) local check; (B) scheduled comparison with the provider.
Decision: B, with fakepay's ledger as the independent record in tests.
Why: it can detect the failure we claim to prevent.
Consequences: failed refunds and old reviews count against us until resolved.

## D-062: Random order for people who queue before opening
Date: 2026-12-24 · Phase: 12 · Status: accepted; refines D-033
Context: pure arrival order rewards scripts that join first.
Options: (A) arrival order; (B) random before opening, arrival order afterwards.
Decision: B.
Why: arriving early gives no advantage, and the rule is easy to explain.
Consequences: early joiners learn their place only at opening.

## D-063: Show something at every phase
Date: 2026-12-24 · Phase: 11 · Status: accepted
Context: the first rail plan had no demo until phase 16, and removed the old engine before its replacement could take payments.
Options: (A) finish the backend first; (B) ship a thin screen with each capability.
Decision: B, with the first full demo in phase 13 and the old engine removed in phase 14.
Why: the project can stop after any phase from 13 and still be shown.
Consequences: two engines sit side by side for three phases.

## D-064: No Redis copy of free berths
Date: 2026-12-24 · Phase: 11 · Status: accepted; refines D-058
Context: D-058 kept a read-only copy in Redis to refuse requests quickly, if measurement showed it helped.
Options: (A) build the copy; (B) send every admitted request to Postgres.
Decision: B.
Why: at the rated 100 admissions/s, hold P99 was 8 to 13 ms on a laptop against a 500 ms target. At 300/s it was 239 ms. A cache would add stale answers and solve no problem we have.
Consequences: the waiting room must be impossible to bypass, because 1,000 requests/s at one run overloads it.

## D-065: Warm every connection before serving
Date: 2026-12-24 · Phase: 11 · Status: accepted
Context: the first rush missed the target although single holds took about 6 ms.
Options: (A) fewer connections; (B) run the engine's queries on each connection first; (C) cache.
Decision: B.
Why: a cold connection spent about 7 ms planning one query, while holding the run lock. Warming cut hold P99 from 837 ms to about 8 ms. Using 4 connections instead of 20 made no clear difference.
Consequences: `cmd/rush` warms its pool now. The API must do the same before it reports ready, including for connections opened later.

## D-066: Runs open and close by the clock
Date: 2026-12-24 · Phase: 11 · Status: accepted
Context: the scope listed a stored run status.
Options: (A) a job that updates a status column; (B) work it out from the run's times and `charted_at`.
Decision: B, using the database clock read after the lock is granted.
Why: a late job cannot open a sale late, and a request that waited past closing time is refused.
Consequences: only charting is stored, because it is an action and not a time.

## D-067: The rail API is its own server
Date: 2026-12-24 · Phase: 12 · Status: accepted
Context: the old server lets anyone sign in by typing a name, serves metrics publicly and cannot start without Redis.
Options: (A) add rail routes to `cmd/server`; (B) a separate `cmd/api`.
Decision: B, with its own session key derived from its own secret.
Why: the new server cannot inherit an old defect, and phase 14 can delete the old one whole.
Consequences: run one or the other on port 8080. Migrations are shared.

## D-068: The queue line moves inside a Redis script
Date: 2026-12-24 · Phase: 12 · Status: accepted
Context: admission needs a fixed rate, fair places, and no loss if a process dies.
Options: (A) a worker that pops people and issues tokens, as before; (B) a line over a sorted set that advances whenever someone asks for their position.
Decision: B, using the Redis clock.
Why: nobody is removed to be admitted, so no crash can lose them, and there is no worker to run.
Consequences: if nobody asks for a while, the next call admits everyone who became due. The line cannot pass the last person waiting.

## D-069: Request limits live in each process
Date: 2026-12-24 · Phase: 12 · Status: accepted; changes `docs/RAIL.md` §14
Context: limits kept in Redis failed every route when Redis failed, and needed a second implementation as a fallback.
Options: (A) Redis with an in-process fallback; (B) in-process only.
Decision: B. Limits that must hold across replicas are elsewhere: unpaid holds in Postgres, code attempts in Redis.
Why: one simple implementation that works in both cases.
Consequences: with N replicas a caller gets up to N times the limit.

## D-070: One worker path for all payment news
Date: 2026-12-24 · Phase: 13 · Status: accepted
Context: news about a payment comes from webhooks, polling, Checkout's reply and the comparison with the provider, in any order.
Options: (A) handle each source separately; (B) every source ends in one settle function keyed by payment ID.
Decision: B. Refund webhooks only make the refund due, and the worker reads its true state.
Why: event order stops mattering, and there is one place to prove correct.
Consequences: a refund needs one more call to the provider than strictly necessary.

## D-071: At most one refund per payment
Date: 2026-12-24 · Phase: 13 · Status: accepted
Context: refunds must never add up to more than the payment.
Options: (A) many refund rows and a trigger that adds them up; (B) one row per payment, retried in place.
Decision: B, enforced by a unique key and a check against a copy of the payment amount.
Why: every rule we have gives money back once. The database enforces it without a trigger.
Consequences: a payment cannot be refunded in two parts.

## D-072: fakepay on visitor runs only when asked for
Date: 2026-12-24 · Phase: 13 · Status: accepted; changes `docs/RAIL.md` §14
Context: startup was to refuse fakepay on visitor runs, but then nobody can try the project without a Razorpay account.
Options: (A) always refuse; (B) refuse unless `DEMO_PROVIDER=fakepay` is set.
Decision: B. The page always names the provider.
Why: a safe default, and a full demo on a laptop.
Consequences: a public deployment must leave the variable unset.

## D-073: Comparison repairs before it reports
Date: 2026-12-24 · Phase: 13 · Status: accepted
Context: a payment found only by comparison is late news, not lost money.
Options: (A) only report it; (B) settle it by the normal rules, then report what is still without a place.
Decision: B. Payments found this way are counted separately as missed.
Why: the passenger gets the ticket or refund without waiting for a person.
Consequences: a rising missed count means webhooks and polling are not working.

## D-074: Promotion belongs to the run change, not to its callers
Date: 2026-12-24 · Phase: 14 · Status: accepted
Context: berths come free in release, expiry, cancellation and charting, and each must promote in the same transaction.
Options: (A) each of them calls promotion; (B) the shared function that locks the run promotes whenever its changes freed a berth.
Decision: B.
Why: a new way to free a berth cannot forget the waitlist.
Consequences: when someone is waiting, a change that frees a berth makes a few more round trips under the lock.

## D-075: No cancellation after charting, and no PNR on the waitlist
Date: 2026-12-24 · Phase: 14 · Status: accepted
Context: the scope did not say either way.
Decision: a finished chart is final, and a PNR means a confirmed berth.
Why: after charting nobody could use a freed berth, and one meaning per identifier is easier to explain. Real waitlisted tickets do have a PNR.
Consequences: a waiting passenger finds their booking through their account, not a number.

## D-076: Waitlist size and charge are demo rules
Date: 2026-12-24 · Phase: 14 · Status: accepted
Context: sources disagree on the deduction, and no source gives a limit we can use.
Decision: 10 parties per coach, stored on the run, and 60 rupees per passenger. Unpaid offers count toward the limit.
Why: nobody should pay for a list that is already full.
Consequences: both need an official source before they are called real rules.

## D-077: The flash-sale engine goes, with its dashboards and workflows
Date: 2026-12-24 · Phase: 14 · Status: accepted
Context: the rail engine now covers the whole passenger path.
Options: (A) keep the old engine for comparison; (B) remove it and everything that only measured or published it.
Decision: B. Its benchmark results stay in `docs/BENCHMARKS.md`, marked as old.
Why: two engines in one repository confuse readers, and one of its tests failed now and then because of a real race.
Consequences: migration 6 drops its tables and cannot be undone. The code stays in Git history.

## D-078: Servers poll Postgres for live events, without Redis
Date: 2026-12-24 · Phase: 15 · Status: accepted
Context: the scope had Redis pub/sub wake the servers, with polling as the fallback.
Options: (A) pub/sub and polling; (B) Postgres LISTEN/NOTIFY; (C) polling only, once per watched run and server.
Decision: C, four times a second.
Why: the fallback has to work anyway, and it is fast enough to watch. One path is easier to test than two.
Consequences: a change shows up to a quarter of a second late. Load grows with watched runs, not with viewers.

## D-079: Server-sent events, resumed by revision
Date: 2026-12-24 · Phase: 15 · Status: accepted
Context: the browser only listens, and must never show a wrong grid.
Decision: server-sent events whose ID is the run's revision. The client applies each revision once and connects again on a gap, a silence, or a heartbeat that names a newer revision.
Why: it is plain HTTP, and one number says exactly what a viewer has.
Consequences: each open page holds a connection. A hidden tab lets go of it.

## D-080: Bots and people never share a run, and the schema says so
Date: 2026-12-24 · Phase: 15 · Status: accepted
Context: faults must never reach a visitor, even through a bug.
Decision: runs have a kind. Faults live in a table that only a rush run can be in, and the provider applies them per order, so a visitor's order at the same provider is untouched.
Why: a rule in the schema holds even if the code is wrong.
Consequences: bots use the same engine with shorter deadlines, set by a second set of rules.

## D-081: Count lost payments from what the bots paid
Date: 2026-12-24 · Phase: 15 · Status: accepted
Context: "0 payments lost", counted from our own payment records, cannot see a payment we never heard of.
Decision: each bot notes the payment ID it got from the provider in a separate table, and the screen compares.
Why: a zero is worth showing only if it could be something else.
Consequences: for a moment a payment may show as "being confirmed". After two minutes without a place it counts as lost.

## D-082: A command removes each guard, in a copy of the code
Date: 2026-12-24 · Phase: 16 · Status: accepted
Context: a green test proves little unless it can go red.
Options: (A) remove guards by hand once; (B) a mutation-testing tool; (C) a short list of guards and a command that removes them.
Decision: C, run by CI.
Why: general tools change random operators in Go only. Our guards are also in SQL, Lua and JavaScript, and we want to name them.
Consequences: whoever changes a guarded line must update the list, because a guard that is no longer found counts as a failure.

## D-083: Keep best fit, for groups and not for sales
Date: 2026-12-24 · Phase: 16 · Status: accepted
Context: best fit was chosen to keep long stretches free. In 3,000 simulated trains it sold 89.93% of seat-legs, against 89.79% for first fit.
Decision: keep it, and stop saying that it sells more.
Why: 84% of groups sit in one bay, against 66%. The choice costs well under a millisecond.

## D-084: No load shedding in the rail engine
Date: 2026-12-24 · Phase: 16 · Status: accepted
Context: the old engine shed load, and its admitted P99 was worse with it (117 ms against 83 ms).
Decision: the queue is the only thing that keeps load down.
Why: it already admits at the rate the engine can take. A second mechanism would need evidence that it helps. The hosted run without a queue confirmed that the queue is needed: hold P99 was 2.8 s without it and at most 354 ms with it.

## D-085: Load clients have their own addresses
Date: 2026-12-24 · Phase: 16 · Status: accepted
Context: limits are per address, and a load test usually comes from one.
Options: (A) a server setting that turns limits off; (B) trust a header; (C) connect from many loopback addresses.
Decision: C.
Why: the server runs as it does for visitors, limits included, and has no switch that could be left on.
Consequences: clients and server share one machine. The proof of work is made easier in these runs, so that solving it does not take the server's share.

## D-086: Opening an account does not wait for the disk
Date: 2026-12-24 · Phase: 16 · Status: accepted
Context: 900 new accounts a second kept all 20 database connections waiting for the log, and holds queued behind them.
Options: (A) more connections; (B) a separate pool for accounts; (C) commit accounts without waiting.
Decision: C, for that one statement.
Why: Postgres writes its log in order. A booking on disk always has its account on disk too.
Consequences: a database crash can lose accounts from the last moment. Their sessions get a 401 when they try to book.

## D-087: A hold reads in the same trip as the lock
Date: 2026-12-24 · Phase: 16 · Status: accepted
Context: with the disk wait gone, holds waited for the run lock, often held by a transaction waiting for our own busy server.
Decision: send the lock and the reads together. Also look up a queue place in one Redis trip, and remember a run for a second while people join.
Why: every trip under the lock is a wait for everyone behind it. Each statement still sees what was committed before it started, so the reads see all earlier holds.
Consequences: joining can look open for up to a second after a run closes. Booking checks again under the lock.

## D-088: Load tests start by hand
Date: 2026-12-24 · Phase: 16 · Status: accepted
Context: the load tests started with every push to a pull request that touched them, and CI ran twice for each push to a pull request into main.
Decision: start load tests by hand. CI runs once for a pull request and once on main, and a newer push cancels the older run.
Why: hosted compute should answer a question, not repeat an answer.
Consequences: a branch without a pull request gets no CI.

## D-089: A draw instead of a stored queue
Date: 2026-12-24 · Phase: 17 · Status: accepted
Context: the queue in Redis keeps an entry per person and answers every poll.
Options: (A) more Redis and more servers; (B) longer polling; (C) a signed ticket and a draw that everyone can work out.
Decision: C.
Why: the cost of waiting no longer grows with the crowd, and people can check that the draw was fair.
Consequences: two tickets can share a place, which is harmless. People who share an address pay for the limit of 4. In the simulation, people behind addresses of 20 were 4.5% of the crowd and won about 1% of the first places.

## D-090: The waiting page asks a cache, not the server
Date: 2026-12-24 · Phase: 17 · Status: accepted
Context: D-089 makes places computable. The page still needs to know how far the line has moved.
Options: (A) a stream per person; (B) one public status, the same for everyone, that a CDN may keep for a second.
Decision: B. The page makes no request of its own until its place comes up. In a crowd of 1,000 or more, the chart comes from a cached snapshot too.
Why: load from waiting depends on the number of cache locations, not on the number of people.
Consequences: what people see is up to two seconds old. The server decides again when a turn is taken. The CDN needs a rule to cache this JSON.

## D-091: Accounts are saved at the first turn
Date: 2026-12-24 · Phase: 17 · Status: accepted, replaces the asynchronous insert
Context: every visitor cost a row, and almost none of them booked.
Decision: the session holds the account until the one-time code is checked. The first recovery code is derived from the secret, so it need not be stored earlier.
Consequences: codes are sent at the turn and not while waiting. Whoever knows the secret could work out first recovery codes; they could already sign sessions.

## D-092: The line speeds up when turns are not taken
Date: 2026-12-24 · Phase: 17 · Status: accepted
Context: people who leave keep their place in the line, because nothing is stored about them.
Options: (A) ask people to say when they leave; (B) double the speed every ten seconds while fewer than half of the turns are used.
Decision: B. Turns given out are still capped at one and a half times the rate.
Why: closed browsers tell us nothing.
Consequences: for a few seconds more people can be due than there are turns. They retry, so order among them is not exact.

## D-093: Count paid bookings in the limit per address
Date: 2026-12-24 · Phase: 17 · Status: accepted
Context: bots that paid at once were never limited (the rated load, phase 16).
Decision: at most 6 live bookings per address and run, paid or not. An IPv6 address counts by its /64. Only trusted proxies may name the client.
Consequences: customers of a mobile network that share an IPv4 address share the limit. Cloudflare reports that such addresses can stand for hundreds or thousands of users. Raise the limits if real users meet them.

## D-094: Nobody books in the first ten seconds of a turn
Date: 2026-12-24 · Phase: 17 · Status: accepted
Context: at 100,000 visitors, bots with an address each were 10% of the crowd and got 45% of the holds. They were faster once a turn began.
Options: (A) admit only as many as there are berths; (B) harder proofs; (C) a pause at the start of each turn.
Decision: C, ten seconds.
Why: people need that time for the code anyway. A lets one idle person block a berth for minutes, and B hurts slow phones most.
Consequences: bots got 22% in the next run. The first refusal comes about 13 seconds after opening, not 5. People who need longer than ten seconds still lose to bots.

## D-095: Upgrade go-redis and scan for known vulnerabilities
Date: 2026-12-24 · Phase: 17 · Status: accepted
Context: under load, one caller got the turn of another. go-redis 9.5.1 can answer out of order after a slow connection (CVE-2025-29923).
Decision: go-redis 9.24.1, Go 1.27.5, and govulncheck in CI. A test with a slow fake Redis fails on the old version.
Why: more retries or longer timeouts would only have made it rarer.

## D-096: Host on AWS
Date: 2026-12-25 · Phase: 18 · Status: accepted; the layout in `docs/AWS.md` is proposed
Context: the owner chose AWS, with $120 of credit. A free mix of Cloudflare, Render and Neon was built and tried locally, then dropped before it was merged.
Options: (A) one small server for about $14 to $18 a month; (B) the same with a managed database, $36; (C) load balancer, two servers, managed database and cache, $113.
Proposal: A all the time, and C for single days to measure.
Why: only A lasts six months on the credit. C is what a real service would use, and a day of it costs about $4.
Consequences: the demo has one point of failure and says so. The account ends with the Free plan unless it is upgraded.

## D-097: Choose berths for people first
Date: 2026-12-25 · Phase: 21 · Status: accepted by the owner
Context: berths are chosen by the tightest gap. Age and kind of berth are ignored, and about one group in six is split over bays.
Options: (A) keep it; (B) one bay first, then lower berths for those who need them, then the tightest gap; (C) let everyone pick from a map.
Proposal: B always, and C only when no queue is open.
Why: in a trial B raised groups in one bay from 83.9% to 88.8% and needed lower berths from at most 78.1% to 98.3%. It sold 0.2 points less. Picking from a map in a rush wastes turns on berths that are already gone.
Consequences: slightly fewer long journeys are served. The trial used random demand and must be repeated with uneven demand.

## D-098: Build the new pages in React and TypeScript
Date: 2026-12-25 · Phase: 24 · Status: accepted by the owner; changes `docs/OVERHAUL.md` §10
Context: the owner wants the project to show full-stack skill as well as backend skill. The pages are plain JavaScript.
Options: (A) Go templates and plain modules; (B) React and TypeScript, built to files the Go binary serves; (C) Next.js with its own server.
Proposal: B, with types generated from `api/rail.yaml`.
Why: A shows no TypeScript or component work. C adds a second server for pages that need none.
Consequences: a second build and its dependencies. Working pages are rewritten, so the old ones stay until the new ones pass the same checks.

## D-099: Go live before adding features
Date: 2026-12-25 · Phase: 18 to 29 · Status: accepted by the owner
Context: the engine is proven, but nobody can open it. The product plan has eleven more phases.
Options: (A) build the product, then release; (B) release one train now, then build.
Decision: B, in five steps: front door, live, full stack, depth, finish. Each step can be the last.
Why: a link to one working train says more than a plan for a hundred, and a release forces the operational work early.
Consequences: the first public version has the old pages. They are replaced in phase 24.

## D-100: Names and contact details are erased, bookings are kept
Date: 2026-12-25 · Phase: 18 · Status: accepted by the owner
Context: the owner wants no rushes or bookings deleted. Real email addresses arrive with sign-in.
Decision: erase names, email addresses and contact fields 30 days after the journey, also inside saved webhooks. Keep bookings, amounts, IDs and hashes. Rushes run only while someone watches, so the disk grows with visitors.
Why: the history stays complete, and nobody's details are kept without need.

## D-101: Keep the printed chart, and add a coach plan to it
Date: 2026-12-25 · Phase: 19 · Status: accepted by the owner
Context: a yellow redesign with new fonts was built as a prototype. The owner found it generic and asked for the original look, more compact, with the new workflow in it.
Options: (A) another redesign; (B) the original look with new pages; (C) the original pages only.
Choice: B, built as working pages instead of a prototype, with four trains so that search has something to find.
Why: the chart look is specific to the subject and already passed the checks. Working pages show more than made-up data.
Consequences: system fonts stay. The coach plan is the first view and the chart the second. A hundred trains, dates and limits across trains stay in phase 20. Phase 24 moves these pages to React.

## D-102: Call the repository tatkal-booking-engine
Date: 2026-12-25 · Phase: 19 · Status: accepted by the owner, who asked for a better name
Context: `flash_sale` named the removed project.
Choice: `tatkal-booking-engine`, for the repository and the Go module. It matches the README title.
Consequences: GitHub redirects the old repository address, but not the old address of the recorded rush.

## D-103: Visitors pay with Razorpay, never with pretend money
Date: 2026-12-25 · Phase: 19 · Status: decided by the owner
Context: `fakepay` was the first thing in the README, and old runs that use it could still be offered.
Choice: Razorpay Test Mode wherever a person pays. `fakepay` only for tests, CI, load runs and the bots of the opening rush, because Razorpay must not be load-tested.
Consequences: search lists only runs of the configured provider. Trying the site needs a free Razorpay test key.

## D-104: Limits across trains lock the account, then the address
Date: 2026-12-25 · Phase: 20 · Status: accepted
Context: a booking locks its run. Two bookings on two trains hold two locks and cannot see each other, so both could pass the same limit.
Options: (A) count without a lock; (B) lock the account row and an advisory key for the address, after the run; (C) counters in Redis.
Choice: B, always in the order run, account, address. An account may have 4 live bookings; an address 6 on one train and 24 in all.
Why: A is wrong under load. C would make Redis decide who gets a berth. One fixed order cannot deadlock.
Consequences: people behind one address wait for each other for the length of a hold. A test asks 50 trains at once.

## D-105: Runs come from a timetable in the repository
Date: 2026-12-25 · Phase: 20 · Status: accepted
Choice: 100 trains in one text file, parsed and checked at startup. Each server adds the runs of the next dates under one advisory lock, and the schema allows one run for a train, date and class. Berths come half an hour before a run opens. One featured run opens every 15 minutes, chosen by arithmetic from the date.
Why: no admin screen, no scheduler to run once, and every server works out the same answer. Late berths keep the tables small.
Consequences: the stops of a train cannot change once it has runs. Old runs are kept, about 7 MB a date.

## D-106: One budget of admissions for all trains
Date: 2026-12-25 · Phase: 20 · Status: accepted
Context: each run had its own rate, so 100 open trains would admit 100 times as many people.
Options: (A) divide by the number of open runs; (B) share by who looked last; (C) a shared clock that moves by the budget divided by the runs with people waiting.
Choice: C, in the queue script. B was built first and let runs get more than the budget when they were looked at in turn.
Consequences: runs share keys, so the queue needs one Redis primary, not a cluster. The rewrite also fixed a line that could save up turns over a long quiet spell.

## D-107: Search and status answer for one journey
Date: 2026-12-25 · Phase: 20 · Status: accepted
Choice: `/status` needs `from` and `to`, and the list of all runs is gone. Summaries are kept in memory for each run and rebuilt only when its revision has changed.
Why: a list of every pair of stations grows with the square of the stops, and a crowd reads it every few seconds.
Consequences: a cache holds one answer for each journey instead of one for each run.

## D-108: Choose berths by an exact search
Date: 2026-12-25 · Phase: 21 · Status: accepted
Context: D-097 set the order of the rules. A greedy choice can miss the best set.
Options: (A) greedy; (B) try every combination; (C) dynamic programming over coaches, bays and who has a berth so far.
Choice: C. It equals B on 3,000 small trains and takes 257 µs at P99 for four coaches.
Consequences: two targets are missed in the hardest demand, and with journeys that cluster at the ends the old rule kept 2 to 3 points more groups together. Both are published. Keeping whole bays free for groups gained 0.1 to 0.2 points and was dropped.

## D-109: Reasons are codes, and only true ones
Date: 2026-12-25 · Phase: 21 · Status: accepted
Choice: each passenger gets one code, saved with the booking and worded by the page. "Not free" and "free, but away from your party" are different codes. A test holds every reason against the berths.
Why: a reason that is sometimes wrong is worse than none.
Consequences: we never ask why someone needs a lower berth, because the answer may be medical.

## D-110: Picking berths needs an empty queue
Date: 2026-12-25 · Phase: 21 · Status: accepted
Choice: a passenger may pick berths while nobody waits. If one is gone, nothing is held and the nearest free set is offered. The same lock and constraint apply. While people wait, the server refuses with `picking_closed`.
Why: in a crowd a picked berth is usually gone, and the turn is spent on finding out.

## D-111: Refresh statistics when berths are added
Date: 2026-12-25 · Phase: 20 · Status: accepted
Context: on a new database each hold read the whole table of berths, because connections had planned while it was empty.
Options: (A) wait for autovacuum; (B) `ANALYZE` in the transaction that adds berths; (C) force custom plans.
Choice: B. Holds over 100 trains went from 278 to 650 a second to 1,411 to 1,628.
Why: A leaves the first minutes slow. C plans every query again, under the lock.

## D-112: What happens to a guest who signs in
Date: 2026-12-25 · Phase: 23 · Status: accepted
Context: a guest may hold a berth, wait in a queue or have tickets when they sign in.
Choice, case by case:

| Case | What happens |
|---|---|
| No account yet | The guest becomes the account. The ID stays, so bookings, holds and a place in a queue stay |
| The account exists | Bookings and messages move to it, the guest is closed and its sessions end. A place in a queue is not moved |
| Both have a booking on one train | Both are kept, because both were promised. The account cannot make a third |
| Two guests (a recovery code used in a browser that has a guest) | The guest in the browser moves into the one the code opens |
| A booking is on its way at that moment | Moving locks the runs, then the users, as a hold does. The booking is either moved or finds the guest closed |
| The guest was never saved | It is saved first, so that there is a row to lock |

Why: nothing people hold may be lost, and nothing may stay with a guest nobody can open. A test signs in while bookings arrive.

## D-113: Signed cookies, checked against the database only where it is read anyway
Date: 2026-12-25 · Phase: 23 · Status: accepted
Options: (A) an opaque ID, read from the database on each request; (B) a signed cookie alone; (C) a signed cookie, and a `sessions` row that can end it.
Choice: C. Joining and waiting read only the signature. Every other passenger route asks the database.
Why: a crowd of a million must not cost a million reads, and signing out must work.
Consequences: a session that was signed out can still wait in a queue, but cannot book. Operator sessions have no row; they last eight hours, and only a new `SESSION_SECRET` ends them early.

## D-114: Which addresses join accounts
Date: 2026-12-25 · Phase: 23 · Status: accepted
Choice: an account is found by the provider's ID. Google and an email code open the same account only for a checked `@gmail.com` address.
Why: a company can give the address of someone who left to someone new. Google documents that its `email_verified` is not proof of who owns such an address today.
Consequences: a person with a company address gets one account for each way in. Joining two accounts by hand is for later.

## D-115: Recovery codes only when asked for
Date: 2026-12-25 · Phase: 23 · Status: accepted
Choice: a guest makes a recovery code on the account page. It is no longer part of every new guest, and accounts have none.
Why: a code nobody asked for is a secret nobody looks after.

## D-116: Guests wait one lane back
Date: 2026-12-25 · Phase: 23 · Status: accepted
Options: (A) all guests in the back lane; (B) a third lane: a guest starts one lane back, and so does each ticket beyond the first four of an address.
Choice: B. Guests and accounts at one address are counted apart, so guests cannot use up a neighbour's places. The page says so before they join.
Why: a new guest is free, so front places for guests would be front places for bots. A was built first, and a small crowd showed its fault: with every guest in one lane, the limit per address does nothing. With 50 bots on each of two addresses, 100 bots won 11 and 12 berths under A, and 4 and 0 under B (`docs/BENCHMARKS.md`).
Consequences: a crowd of guests alone behaves as it did in `docs/BENCHMARKS.md`. Phase 26 measures a mixed one.

## D-117: A turn code by email, with a way out
Date: 2026-12-25 · Phase: 23 · Status: accepted
Choice: people who signed in get the code of their turn by email. If the mail server refuses it, the page shows the code and says why. After 20 seconds they can ask to see it.
Why: a turn lasts five minutes, and a slow mail server must not cost someone a berth. The code proves little here: the person has signed in already.

## D-118: Operators need an authenticator
Date: 2026-12-25 · Phase: 23 · Status: accepted
Options: (A) a library; (B) RFC 6238 in 10 lines, held against its published examples.
Choice: B. Each code works once, on every server. The API refuses to start with a password and no authenticator secret.

## D-119: Applied webhooks lose their body
Date: 2026-12-25 · Phase: 23 · Status: accepted
Context: the security review of sign-in found that deleting an account left the payer's email and phone in saved webhooks.
Options: (A) search them when an account is deleted; (B) drop the body once it is applied.
Choice: B. The event ID stays, so a repeat is still noticed. A body we could not read is kept until someone has looked.
Why: a refund can arrive after the account is gone, and A would miss it.

## D-120: Few packages for the pages
Date: 2026-12-25 · Phase: 24 · Status: accepted
Choice: the browser gets `react` and `react-dom` and nothing else. Building needs `vite`, `@vitejs/plugin-react`, `typescript` and `openapi-typescript`. Tests need `@playwright/test`, `@axe-core/playwright` and `pg`, which moves deadlines in the test database.
Why: each package is code to trust and to update. Seven addresses need 60 lines of our own, not a router. TypeScript stays at 5.9, because `openapi-typescript` 7 asks for version 5.
Consequences: a page pays about 75 kB for React before our own code.

## D-121: A plain go build still works
Date: 2026-12-25 · Phase: 24 · Status: accepted
Options: (A) commit the built files; (B) require Node; (C) embed the build if it is there, and a stand-in page if not.
Choice: C. Built files are not in Git.

## D-122: The API document is checked from both sides
Date: 2026-12-25 · Phase: 24 · Status: accepted
Choice: the page types are generated from `api/rail.yaml`, and CI fails when they are old. Every answer in the Go API tests is held against the same document.
Why: generated types only prove that the page believes the document. The first run of the second check found three undescribed fields, a missing error code and an undescribed answer.

## D-123: The booking is a store without page code
Date: 2026-12-25 · Phase: 24 · Status: accepted
Choice: `web/src/book/engine.ts` asks the server where you are and holds one state. React draws it.
Why: the rules about reloads, retries and polling were hard won, and moved over with little change. State spread over components would hide them.

## D-124: Offline keeps the last screen
Date: 2026-12-25 · Phase: 24 · Status: accepted
Choice: if the server cannot be reached, is busy or fails, the page keeps what it knew and says since when. The error page is for those we know nothing about.
Why: someone who holds a berth should not lose sight of the deadline because of a tunnel.

## D-125: Pictures are compared on Windows
Date: 2026-12-25 · Phase: 24 · Status: accepted
Options: (A) a Linux container for everyone; (B) a Windows job in CI.
Choice: B. The owner's machine has no Docker, and letters are drawn differently on each system. Up to 2% of the dots may differ. Only one picture of a booking shows the whole coach, so the set stays near 6 MB.
Consequences: the hosted Windows version may still draw letters differently. The first CI run will tell.

## D-126: The policy stays strict for Razorpay
Date: 2026-12-25 · Phase: 24 · Status: accepted
Context: Razorpay's script sets inline styles on our page, and our policy refuses them.
Choice: keep refusing. The window opens and works; allowing inline styles would weaken every page for a cosmetic detail.

## D-127: Only accounts keep passengers
Date: 2026-12-25 · Phase: 24 · Status: accepted
Choice: up to eight, saved when the person ticks a box, part of the data download, and erased with the account. Guests have none.
Why: a guest's browser may be a shared one.

## D-128: The distributed limiter is a service of its own
Date: 2026-12-26 · Phase: 22 · Status: accepted
Context: `docs/PRODUCT.md` §7 planned a package in this repository. The owner made it a project of its own, Seki, and this engine its first user.
Options: (A) a package here; (B) Seki inside this process; (C) Seki as a service, asked over gRPC.
Choice: C. If it is away, degraded or knows no such limit, the server counts by itself as before, and asks again after a second.
Why: a limiter must never take the site down. The limits stay one table in Go, and a test keeps the policies of Seki equal to it.
Consequences: one more process to run, and about a millisecond for each limited request on one machine. The Go SDK brings gRPC and newer versions of pgx and the Prometheus client. Postgres still decides every cap on bookings.
