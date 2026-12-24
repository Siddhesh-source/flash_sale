# Progress

Current phase: **Phase 16**. Proofs are done; the rated load still has to run on GitHub. Open from phase 15: the comprehension test, which needs five people. Open from phase 13: three sandbox checklist steps that need a person to pay. Scope: `docs/RAIL.md`. Prompts: `prompt.md`.

| # | Phase | Status | Notes |
|---|---|---|---|
| 0 | Audit and plan | Done (2026-12-16) | Audit in `docs/OVERHAUL.md` §2; docs, prompts and blog plan written |
| 1 | Honest and green | Done (2026-12-16) | Builds; vet and lint clean; unit tests pass under `-race` in CI; README claims removed; dead code deleted |
| 2 | Data model and Postgres invariant | Done (2026-12-16) | New schema (goose, on startup); `internal/store` with idempotent transitions; 7 tests against real Postgres, in CI too |
| 3 | Redis gate and reserve/confirm/release | Done (2026-12-16) | Embedded one-transition Lua scripts, store-backed ordering, HTTP flow and real Redis/Postgres regression tests |
| 4 | Expiry, reconciler, outbox, payment saga | Done (2026-12-16) | Atomic expiry claims, CAS reconciliation, transactional outbox relay and guarded payment simulator |
| 5 | Identity and API contract | Done (2026-12-16) | HS256 identity, ownership checks, rate limits, RFC 9457 errors and OpenAPI route contract |
| 6 | Proof suite | Done (2026-12-16) | Tagged real-service proof suite; `make verify` runs invariant, failure-matrix, linearizability, mutation and fuzz checks |
| 7 | Benchmarks | Done (2026-12-17) | Hosted three-run baselines and stampede plus a ten-minute mixed-traffic run; process telemetry and PNG charts are recorded in `docs/BENCHMARKS.md` |
| 8 | Reliability add-ons | Done (2026-12-17) | Adaptive AIMD reserve shedding, hosted 2x overload comparison, and a measured no-sharding hot-key decision |
| 9 | Fairness and abuse add-ons | Done (2026-12-17) | Signed waiting-room admission, PoW challenges, account/IP velocity limits, k6 fairness scenario, and hosted human/bot measurement |
| 10 | Control room, deploy and polish | Closed early (2026-12-24) | Storefront and admin shell shipped; stampede and chaos panels were not built and move to phase 15 |
| 11 | Engine core: schema, run lock, allocation | Done (2026-12-24) | `internal/booking`, `cmd/rush`; Redis copy measured as unnecessary. Passed CI with `-race` |
| 12 | Identity, waiting room, booking API, read-only grid | Done (2026-12-24) | `cmd/api`, `internal/railapi`, `internal/waitingroom`, `internal/identity`, `api/rail.yaml` |
| 13 | Payments and the passenger path | Done except three sandbox steps (2026-12-24) | `internal/cashier`, `internal/razorpay`, `internal/fakepay`, `cmd/fakepay`. Checklist in `docs/PAYMENTS.md`: failure, closed tab and refund still to try |
| 14 | Waitlist, cancellation, charting, notifications | Done (2026-12-24) | `internal/booking/waitlist.go`, `notify.go`. Old engine, its tables, storefront and dashboards removed |
| 15 | Live events and the rush screen | Done except the comprehension test (2026-12-24) | `internal/rush`, `internal/railapi/live.go`, `/rush`, `cmd/record`, `site/` |
| 16 | Proof and benchmarks | In progress | Proofs done. The rated load needs a hosted run |
| 17 | Production readiness and release | Not started | Needs a hosting decision |

## Blog status

Phase 4 is complete: expiry, reconciliation, transactional outbox delivery and the payment simulator are implemented and covered by real-service regression tests when `TEST_DATABASE_URL` and `TEST_REDIS_URL` are set.

| Post | Status |
|---|---|
| 1. Seven ways my flash sale oversold | Draft ready; publish after phases 3 and 4 |
| 2. One state machine, enforced twice | Outline and diagrams |
| 3. The safety net that oversold | Outline and diagrams |
| 4. Proving it never oversells | Outline and diagrams |
| 5. 50,000 users, 1,000 items | Outline and diagrams |

## Later

Ideas parked for after the current phase. Nothing here is built without moving it into a phase first.

- **Later:** real identity-provider integration, refresh tokens and key rotation.
- **Later:** generated OpenAPI clients and richer schema validation; CI currently checks route coverage.

- **Later (rail):** RAC, partly confirmed bookings, other quotas, train cancellation, Premium Tatkal, and email or SMS notifications.

- Raw webhook bodies are kept for good; `docs/RAIL.md` §14 wants them erased 30 days after the run.
- Rush runs are kept for good, about 25 an hour while a server runs. Phase 17 needs a rule for deleting old ones that the payment comparison can live with.
- The rush runs whether or not anyone watches. Starting only for viewers would save a small host some work.
- Not run: the `/design-review` skill. The screens were checked by hand and with axe instead.
- Grafana and Prometheus setup went with the old metrics. Phase 17 needs new alerts and dashboards for the `rail_*` and `http_*` metrics.
- A passenger with a confirmed ticket finds it after the run closes only through its link. A list of their bookings would help.
- **Needs the owner:** the limit per address counts only unpaid holds, so bots that pay at once are not held back. In a local trial, 100 bot accounts on 2 addresses took 48 of 95 holds, and 900 people took 47. A limit on all live bookings per address would stop that, but it would also limit people who share one address.
- fakepay forgets its ledger when it restarts. Hosting it needs a file or its own database.
- Automated browser tests for every passenger state (`docs/RAIL.md` §4.2), once the payment states exist.

## Log

- **2026-12-24, phase 16 (in progress):** Five events now arrive in all 120 orders, for holds and for waitlist offers, and every end is the right one. `cmd/guards` removes 46 guards one at a time and a test notices each. Its first run found a weak test: without its guard the queue stood still, and the test passed because it only checked that few people got in. Best fit turned out to sell hardly more than first fit. `cmd/load` sends a crowd through the real HTTP API, each client from its own address. The rated load waits for a hosted run, because this machine has no real Redis.
- **2026-12-24, phase 15:** Changes reach the browser as numbered server-sent events, read from Postgres once per watched run. A test runs the page's own code in Node against the real server, loses, repeats and cuts events, always loses the last one, and compares the grid with the database. Bots now rush a run of their own every few minutes. With every payment fault on, 250 bots made 60 payments and each one found its place, while a visitor at the same provider was not affected. Anyone can try to sell a berth twice and read the refusal from Postgres; a test drops the constraint to prove the button would admit it. One rush is recorded for the static site. Axe found nothing on either page, and both fit 320px. **Comprehension test: not run,** because it needs five people who do not know the project.
- **2026-12-24, phase 14:** A full train now offers a waitlist. Any transaction that frees a berth promotes the next party that fits, cancelling follows the quoted terms, and charting closes a run in one transaction. The event replay checks the promotion rule after every revision, and an independent query checks it again. Tests cover promotion racing cancel in both orders, a connection killed just before the chart commits, a random run with everything at once, and partial refunds against fakepay's ledger with faults on. Three guards were removed one at a time, and the tests failed each time. The page was walked by hand: joining, waiting, stale terms after a promotion, cancelling, an unconfirmed ticket after charting, news, and 320px. Then the flash-sale engine, its tables and its storefront were removed.
- **2026-12-24, phase 13:** A person can book, pay and see a ticket. Captured money becomes a ticket, a refund or a review in one settle function under the run lock. Tests cover every event order, both sides of the deadline, orders racing, lost replies, a crash after a webhook is saved, and failed refunds. One test runs 72 passengers and two workers with every fault on, then checks our records against the fake provider's own ledger. The page was walked by hand: paid, failed then paid, late payment refunded, and a lost webhook with the browser closed. Against Razorpay Test Mode, orders, listing and the comparison work and a person paid by test card and got a ticket. Failure and refund there are not yet tried.
- **2026-12-24, phase 12:** Added `cmd/api`, a separate server for the rail engine that starts without Redis. Guest accounts with one-time recovery codes, operator sign-in, simulated one-time code, waiting room, booking API with stable error codes, and a page with the live chart. Tests cover defects R1, R2 and R6 to R10 through the real router, and the queue draw is checked with 2,000 people. The page was walked by hand in a browser: every state, refreshes, 320px, a full chart, an expired hold and Redis stopping mid-session. There are no automated browser tests yet. Locally Redis was a stand-in (miniredis); CI uses the real one.
- **2026-12-24, phase 11:** Built `internal/booking`: hold, release and expire under one lock per run, best-fit berths, server-side fares, gap-free `run_events`, and an audit that ignores the `active` flag. The schema refuses eleven kinds of bad row through direct SQL. Tests cover contention, retries, exact deadlines, lock waits and event replay; two of them fail when the run lock is removed. Added `cmd/rush` and `make rush`. Moved Compose, benchmarks and proof containers to Postgres 18, and put a lock around migrations. Two surprises: cold connections planned queries while holding the lock (hold P99 837 ms cold, 8 to 13 ms warm), and PL/pgSQL ends an `IF` at the first `THEN`, even one inside a `CASE`.
- **2026-12-24, rail scope finalised:** Three independent reviews raised 47 findings, with overlap. Version 2 of `docs/RAIL.md` moves all allocation into Postgres behind one lock per run, reduces Redis to a read-only copy, adds a comparison with the payment provider, and reorders the phases so each can be shown. Local PostgreSQL 18 probes guided the locking choice. The defect list is now R1 to R12. No application code changed.
- **2026-12-24, rail scope (first version):** Wrote `docs/RAIL.md`, the production scope for a Tatkal booking engine with leg-based berths, Razorpay Test Mode, waitlist and charting. Probed the overlap constraint on local PostgreSQL 18. Code reading found nine defects (R1 to R9), including self-service admin access and payments lost on a crash. No application code changed.

- **2026-12-17:** Drafted the Phase 10 visual foundation in `DESIGN.md`: one flagship event, IBM Plex typography, restrained light palette, 8px spacing tokens, responsive rules, state-first component guidance, and three realistic screen previews. The design review gate remains pending before UI implementation.
- **2026-12-17:** Implemented the public Night Signals storefront and `/event/{id}` detail route with embedded assets, live sale hydration, before-start/open/paused/sold-out/ended/error states, mobile-first layout, and reduced-motion support. The waiting-room action remains a handoff for the next UI update.
- **2026-12-17:** Added a GitHub Pages workflow that publishes the same frontend as a static staging preview. The page accepts an explicit API origin for live integration and otherwise shows the truthful unavailable state because Pages cannot run the Go API.
- **2026-12-17:** Implemented the waiting room, persisted demo identity, queue polling/WebSocket updates, admission proof, idempotent reservation, release recovery, owner-checked reservation status, and asynchronous payment pending/paid/failed/expired compositions. Payment confirmation waits for backend state and never treats the browser response as proof of payment.
- **2026-12-17:** Replaced generic storefront copy with an authored event world: Asha Rao's Mumbai homecoming as the flagship, plus The Last Monsoon premiere and Midnight Radio as editorial discovery cards. The copy now gives the sale a reason to matter without pretending the preview is a live catalogue.
- **2026-12-17:** Ran an anti-slop pass on the storefront. Removed gradient initials cards and the generic door illustration; replaced them with a typographic Asha Rao stage mark and a simple numbered programme list with stronger editorial hierarchy.
- **2026-12-17:** Expanded the public surface into a compact city-first storefront: Mumbai location/search, category rail, event discovery tiles, local event imagery, merch preview, lightweight bag drawer, and a separate event detail route that keeps the reservation flow intact. The Go server and embedded assets remain the deployment boundary; no frontend framework was added.
- **2026-12-17:** Added a story-led high-demand callout to the Asha Rao feature tile. It explains why the room is moving and labels the sold-through signal without inventing a percentage or fake live counter.
- **2026-12-17:** Reframed the discovery hero around a FIFA Fan Fest matchday event, added Sport to the category rail, moved Asha Rao to a secondary tile with corrected title formatting, and added complimentary Final Whistle fan-kit add-ons in merch.
- **2026-12-17:** Replaced the incorrect basketball asset with a football image and rebalanced the FIFA feature into a fixed image column plus compact copy/demand column. Mobile collapses back to a controlled image-first stack.

- **2026-12-17:** Added five execution-ready UI productization prompts for the premium events experience. The prompts make typography, spacing, hierarchy, accessibility, performance and `/design-review` gates explicit while keeping customer and operator surfaces separate.
- **2026-12-17:** Added four sequenced product implementation prompts for the flagship storefront, premium purchase experience, sandbox payment settlement, and operator control room.
- **2026-12-17:** Added the separate `/admin` control-room surface with admin-token gating, sale snapshot loading, a progressive operational signal table, and an explicit disconnected state for the not-yet-available `/admin/stream` feed. The storefront remains unchanged.

- **2026-12-17, phase 9:** Added FIFO Redis waiting-room admission with fixed ten-user batches, HMAC-signed five-minute tokens, queue-position WebSocket events, difficulty-scaled Hashcash proofs, and separate account/IP reservation velocity buckets. Added `k6/fairness.js`; hosted run `50008533371` measured 50% human success versus 0% bot success with all bounded-response checks passing. The admission payload now always includes zero proof difficulty, and position polling refreshes due admissions safely.

- **2026-12-17, phase 8:** Ran hosted 2x overload at 4,000 arrivals/s with shedding on and off. Shedding admitted-request P99 was 116.71 ms versus 82.57 ms without shedding; shed responses had 138.75 ms P99, no unexpected server errors, and the final invariant reported zero oversold stock. The single-key Redis/Postgres path measured 2,833 ops/s versus 3,809 ops/s across 16 independent sale keys. Because the multi-key comparison changes Postgres row contention too, it does not isolate Redis as the bottleneck; hot-key sharding is deferred.

- **2026-12-17, phase 8:** Added an adaptive AIMD concurrency limiter in front of reserve. Requests past the current limit receive an immediate `503` with `Retry-After: 1`; Prometheus exposes the limit, in-flight count and shed total. Hosted overload and hot-key measurements are recorded above.

- **2026-12-17, phase 7:** Ran the hosted benchmark workflow three times for each reserve path and the 1,000-unit stampede. The median baseline rates were 2,186.32 ops/s for row locking, 5,710.73 ops/s for conditional Postgres, and 2,270.38 ops/s for Redis plus Postgres. The 50k-arrival stampede completed 5,889.50 iterations/s with 140.45 ms P50, 347.40 ms P95, 470.59 ms P99 and zero oversold checks.

- **2026-12-17, phase 7:** Ran one ten-minute mixed-traffic workload at 2,000 offered iterations/s. It completed 1,200,001 iterations at 1,983.44 iterations/s with 0.40 ms P50, 0.84 ms P95, 2.65 ms P99, zero server-error checks, and a passing final zero-oversold check. After startup, goroutines remained at 1,027–1,030 and resident memory remained between 79.9 and 88.9 MiB. Added reproducible PNG charts under `docs/img`.

- **2026-12-16, phase 6:** Added a tagged proof suite with 5,000 concurrent clients, two-sweeper expiry races, CAS reconciliation races, failure-matrix tests, Porcupine reserve histories, a Lua state-guard mutation sentinel and fuzzed request decoders. `make verify` is now the single local and CI gate; service-backed proof tests use CI's real Redis/Postgres services or opt-in testcontainers.

- **2026-12-16, phase 3:** Rewired reserve, confirm and release onto `internal/store`. Redis now embeds one atomic script per transition; reserve owns idempotency and the one-active-hold user limit, compensates once when Postgres rejects a hold, and confirm writes Postgres before Redis. Added C1, C2, C4, C6 and C7 regression tests using real services. Deleted the old expiry, reconciler and order paths until their phase arrives.

- **2026-12-16, phase 5:** Replaced caller-supplied identity with HS256 bearer tokens issued by the demo endpoint. Admin-only sale management, reservation ownership checks and WebSocket authentication now derive identity from verified claims. All handlers map typed domain errors once to RFC 9457 problem documents; authenticated requests rate-limit by subject and public requests by IP. Added an OpenAPI contract and a CI route coverage check.

- **2026-12-16, phase 2:** Replaced the three old migrations with one goose migration (embedded, applied on startup): `sales` with `held`/`sold` and `CHECK (held + sold <= total_stock)`, `reservations` (text `user_id`, no FKs to users/items), `orders` (unique `reservation_id`, cents), `outbox`, append-only `audit_log`. New `internal/store`: `HoldStock`, `ConfirmReservation`, `ReleaseReservation`, `ExpireReservation`, each one SQL statement. Tests against real Postgres: the CHECK rejects oversells directly; 1,000 concurrent holds on 100 units leave exactly 100 held; every transition is safe to repeat; confirm after the deadline fails. CI gained a Postgres service. Upgraded testcontainers so its Docker client builds alongside goose's dependencies.

- **2026-12-16, phase 1 (fix):** The first CI run was red: `go test -race` found a data race in the WebSocket hub (the race detector can't run locally). Root causes: publishers iterated a room map after releasing the lock; `PublishToUser` could send on a channel the hub had closed; a slow client could be closed twice; and with separate register/unregister channels an unregister could overtake its register and leak the client. Rewrote the hub so one goroutine owns all state and receives every operation through one FIFO channel. Two regression tests (stress-run 500×). Lesson: "green locally" without `-race` isn't green.
- **2026-12-16, phase 1:** Fixed `go.mod` (impossible go-redis contrib version; `otelchi` moved to `github.com/riandyrn/otelchi`), committed `go.sum`, Go 1.27, module renamed to `github.com/Siddhesh-source/flash-sale`. Fixed the 5 compile errors. Deleted `internal/streams`, `internal/slo`, the Redis read replica, viper and an unused idempotency middleware. New typed env config with validation (+ tests). One root context now stops every background goroutine on shutdown; the WebSocket hub had no way to stop, and goleak caught it once tests could run. Recorded HTTP latency (the middleware started a timer it never used). Every previously ignored error is now handled or logged. Integration and chaos tests moved behind build tags. README rewritten with no unmeasured claims. CI: build, vet (all tags), `go test -race`, golangci-lint v2.
- **2026-12-16:** Audited commit `4413eb8`: it doesn't build (B1–B5), seven overselling bugs (C1–C7), and it can't complete a purchase. Wrote `docs/OVERHAUL.md`, `prompt.md`, `CLAUDE.md`, `docs/BLOG.md`, `docs/CONTENT.md` and `docs/DECISIONS.md`.
- **2026-12-17, storefront polish:** Replaced the football feature's tall split layout with a short vertical stack. The football image now uses bounded aspect ratios on desktop and mobile, so the source stays inside its container without an oversized crop or overflow.
- **2026-12-17, storefront polish:** Removed the duplicate football image from the discovery hero after browser review showed the split banner stretching the text column and leaving a blank image column. Restored the previous portrait football asset in the featured event card, where it fits the short image frame cleanly.
- **2026-12-17, UI release pass:** Protected `/admin/stream` now exposes the existing sale snapshot and service health without inventing missing signals. Added visible focus coverage, reduced-motion scrolling, touch-sized text actions, Vercel static routing, and Playwright checks at desktop and narrow widths. The remaining backend signal producers are parked under Later.
- **2026-12-17, staging UX:** Clarified the operator login failure on static hosting. GitHub Pages now directs users to attach a deployed API with `?api=<API_ORIGIN>` instead of presenting a missing endpoint as a bad operator identity.
- **2026-12-17, staging UX fix:** Vercel returns `405 Method Not Allowed` for the static preview's missing auth route, so the admin login now treats both `404` and `405` as an unattached API and shows the `?api=<API_ORIGIN>` recovery path.
