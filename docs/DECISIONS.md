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
