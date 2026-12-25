# Build prompts

**Current work: "Product phases (18 to 29)" at the end.** Phases 1 to 17 are done and stay as a record.

One prompt per phase. Run them **in order**, one per session. Paste the **ground rules** and then the phase prompt. A phase is done only when its "Done when" list is fully true.

---

## Ground rules (paste with every prompt)

```text
You are working on flash-sale, a Go flash-sale inventory engine. Before writing code:
read CLAUDE.md, docs/OVERHAUL.md, docs/PROGRESS.md and docs/DECISIONS.md.

Quality bar
- Correctness first, then proof, then speed, then features.
- Every state change follows the state machine in docs/OVERHAUL.md §3.1. Every
  transition is atomic and idempotent: running it twice has the same effect as once.
- Postgres is the source of truth and enforces sold + held <= total_stock. Redis is a fast gate.
- No claim without evidence: never write a performance or reliability number unless it
  was measured in this phase and recorded in docs/BENCHMARKS.md.

Simplicity bar
- Standard library first. Allowed: chi, pgx, go-redis, goose, testify, testcontainers,
  porcupine, toxiproxy client, a JWT library, uPlot/htmx for the UI. Ask before adding anything else.
- No ORM, no DI framework, no generic repository layer, no "utils" package.
- An interface only when two real implementations exist.
- Packages are named after domain concepts (sale, reservation, expiry), not layers.
- Prefer one clear function over three clever ones. Delete code that does not serve the plan.
- If a design needs more than two sentences and one diagram to explain, simplify it.

Engineering bar
- Errors: wrap with context (fmt.Errorf("reserve: %w", err)); map to RFC 9457 problems at
  the HTTP edge only; never leak internal errors to clients.
- Context and timeouts on every network call. No goroutine without a way to stop it.
- Logs: log/slog, JSON, include trace_id, sale_id and reservation_id where known.
- Tests: table-driven where it fits; real Redis and Postgres via testcontainers for
  anything touching storage; `go test -race` must pass.
- Keep `go vet`, golangci-lint and the full test suite green. Never commit red.

Scope
- Do only this phase. If you notice something for a later phase, add it to
  docs/PROGRESS.md under "Later" instead of building it.
- If the plan is wrong or unclear, stop and say so. Do not improvise a new design.

Finish every phase by
1. Running: go build ./... && go vet ./... && go test -race ./... (and make verify once it exists).
2. Updating docs/PROGRESS.md (what's done, what's next), appending to docs/DECISIONS.md
   for every decision made, and adding a field note to docs/CONTENT.md for the blog
   this phase feeds (what happened, surprises, numbers, a diagram idea).
3. Committing with a clear message. Push only if everything is green.
```

---

## Phase 1: Honest and green

```text
Goal: the project builds, CI is green, and nothing in the repo claims more than the code does.

Do
1. Fix go.mod: remove the invalid go-redis contrib requirement; replace the otelchi import
   with github.com/riandyrn/otelchi; run go mod tidy; commit go.sum. Move to the current Go
   release in go.mod and CI.
2. Fix the five compile errors listed in docs/OVERHAUL.md §2.1 (B4).
3. Delete dead code: internal/streams, internal/slo, the Redis read replica (code,
   config, compose service), and viper (read config from environment variables with a
   small typed Config struct and validation at startup).
4. Rename the module to github.com/Siddhesh-source/flash-sale.
5. README: remove every unmeasured number and the "Results" section. Add a short
   "Status: being rebuilt, see docs/OVERHAUL.md" note. Fix endpoint docs to match the code.
6. Make CI run: build, vet, golangci-lint, unit tests. Chaos tests stay but are not
   required yet.

Done when
- CI is green on main.
- grep finds no unverified numbers in README.md.
- docs/PROGRESS.md lists phase 1 as done.

Blog: field note for Blog 1 (what "it doesn't even compile" taught you about trusting READMEs).
```

## Phase 2: Data model and the Postgres invariant

```text
Goal: Postgres alone refuses to oversell, even with no Redis at all.

Do
1. Replace the migrations with goose migrations implementing docs/OVERHAUL.md §3.6:
   sales (price_cents, total_stock, held, sold, per_user_limit, starts_at, ends_at, status,
   CHECK (held >= 0 AND sold >= 0 AND held + sold <= total_stock)), reservations
   (user_id TEXT, status, expires_at, idempotency_key), orders (UNIQUE reservation_id,
   amount_cents), outbox, audit_log (keep append-only protection).
   Partial unique index: one active (reserved/confirmed) reservation per user per sale
   when per_user_limit = 1.
2. Drop the users and sale_items tables and foreign keys.
3. Run migrations on startup and in CI.
4. Write a small package `store` with one function per transition, each a single
   conditional statement or short transaction, e.g. HoldStock, ConfirmReservation,
   ReleaseReservation, ExpireReservation, each using WHERE status = 'reserved' and
   RETURNING to detect "already done".
5. Tests against real Postgres: 1,000 goroutines calling HoldStock on 100 units must end
   with exactly 100 held; double release must change nothing the second time;
   confirm after expiry must fail.

Done when
- The constraint test proves Postgres rejects an oversell on its own.
- Every store function is idempotent and tested for "called twice".

Blog: field note for Blog 2 (the constraint as the last line of defence; include the CHECK).
```

## Phase 3: Redis gate and the reserve/confirm/release flow

```text
Goal: the full happy path works end to end, and C1, C2, C4, C6 and C7 are fixed.

Do
1. Replace the Lua scripts with one script per transition, all keys hash-tagged {sale:<id>}:
   reserve.lua (idempotency SET NX → per-user limit → available > 0 → decrement → create
   res hash state=RESERVED → ZADD expiry), confirm.lua, release.lua, compensate.lua.
   Each checks the current state in the res hash and is a no-op if the transition already
   happened. Document each script's keys, args and return codes at the top.
2. Implement the write ordering in docs/OVERHAUL.md §3.2 exactly: reserve = Redis then
   Postgres (compensate on failure); confirm = Postgres then Redis.
3. Handlers: POST /sales/{id}/reservations, POST /reservations/{id}/confirm,
   DELETE /reservations/{id}, GET /sales/{id}. Use a temporary X-User-ID header until
   phase 5 (mark it TODO(phase5)).
4. Write each fixed bug as a regression test named after it (TestC1_ConfirmFailureDoesNotDoubleRelease, ...).
5. Per-user limit and idempotency are enforced inside reserve.lua, not in Go.

Done when
- A curl walkthrough in README works: create sale → reserve → confirm.
- Regression tests C1, C2, C4, C6 and C7 pass with -race.

Blog: field notes for Blog 1 (each bug and its fix) and Blog 2 (why each script is one transition).
```

## Phase 4: Expiry, reconciler, outbox and payment saga

```text
Goal: holds expire reliably on any number of replicas, Redis drift is repaired safely,
events are never lost, and payments settle exactly once. Fixes C3 and C5.

Do
1. Delete the keyspace-notification expiry handler. Add expire.lua (claims due IDs from
   the expiry zset with ZRANGEBYSCORE + ZREM in one call, transitions each
   RESERVED → EXPIRED) and a sweeper goroutine on every replica. Add the Postgres backstop
   (expire reservations past expires_at that Redis missed).
2. Rewrite the reconciler: compute expected counts from Postgres, apply with
   reconcile.lua as a compare-and-set; abort and retry if counts moved. Emit
   reconciliation_drift and reconciliation_corrections metrics.
3. Transactional outbox: every transition writes an outbox row in the same transaction;
   a relay publishes unpublished rows (WebSocket fan-out, payment simulator) and marks
   them published. At-least-once delivery, so consumers are idempotent.
4. Payment saga (add-on 5): an in-process simulator with configurable failure rate,
   latency, duplicate and out-of-order webhooks. CONFIRMED → PAID or FAILED; FAILED and
   payment timeout return stock exactly once.
5. Tests: expiry on two concurrent sweepers processes each hold once; reconciler under
   concurrent reserves never overwrites; webhook chaos keeps invariants.

Done when
- C3 and C5 regression tests pass.
- Killing and restarting the server loses no expiries and no events.

Blog: field notes for Blog 3 (lossy expiry, the reconciler that oversold, the outbox).
```

## Phase 5: Identity and API contract

```text
Goal: identity is proven, not claimed; errors are clean; the API has a written contract.

Do
1. JWT (HS256, secret from env): POST /auth/demo-token issues a token for a user name;
   an `admin` role for sale management. Remove X-User-ID everywhere.
2. Ownership checks on confirm and release; WebSocket auth by token.
3. Rate limit by authenticated user, plus a per-IP limit for anonymous routes.
4. Errors: one helper that writes RFC 9457 application/problem+json with the status codes
   in docs/OVERHAUL.md §3.5. Domain errors are typed (errors.Is), mapped once at the edge.
5. Write api/openapi.yaml for every route; add a CI check that routes and spec agree.

Done when
- No handler returns err.Error() to a client.
- Tests cover 401, 403 (not your reservation), 404, 409, 410 and 429.

Blog: field note for Blog 2 (designing errors as part of the API).
```

## Phase 6: Proof suite

```text
Goal: every guarantee in docs/OVERHAUL.md §4 is enforced by a test that runs in CI.

Do
1. Invariant stress test: 5,000 goroutines run a random mix of reserve, confirm,
   release, expire (short TTL) and idempotent retries against testcontainers Redis and
   Postgres. After the system settles: sold + held <= stock, Redis equals Postgres, every
   order maps to exactly one confirmed reservation.
2. Linearizability: record each operation's call and return times and results; model the
   sale as a counter with holds; check with porcupine. Save a visualization on failure.
3. Fault injection: Toxiproxy between the app and Redis/Postgres (latency, reset,
   timeout); kill the server mid-confirm and restart. Re-run invariant checks after each.
4. Implement every row of the failure-mode matrix (§4) as a named test.
5. Fuzz the request decoders.
6. Add `make verify` (everything) and run it in CI; add the badge to the README.

Done when
- make verify is green locally and in CI.
- Breaking any one Lua script on purpose (e.g. remove the state check) makes the suite fail.
  Prove this once and record it in docs/CONTENT.md.

Blog: field notes for Blog 4 (include the "mutation" check above; it's the most convincing paragraph).
```

## Phase 7: Benchmarks

```text
Goal: real, reproducible numbers, and the trade-off chart that answers "why Redis?".

Do
1. Rewrite k6: stampede (1,000 units, 50,000 VUs, constant-arrival-rate), sustained
   (10 min mixed). Assert oversold == 0 from the API at the end of every run.
2. Add the baseline: a tiny Inventory interface with three implementations
   (Postgres SELECT FOR UPDATE, Postgres conditional UPDATE, Redis gate + Postgres).
   This is the one place an interface is justified; keep it to the reserve path.
3. Run each scenario 3 times; report the median. Record hardware, OS, Go/Redis/Postgres
   versions, exact commands and raw k6 JSON in docs/BENCHMARKS.md.
4. Generate charts (throughput and P99 per implementation) as PNGs in docs/img/.
5. Fill the README numbers and resume bullets only from docs/BENCHMARKS.md.

Done when
- docs/BENCHMARKS.md lets a stranger reproduce every number.
- No goroutine or memory growth over the sustained run.

Blog: field notes for Blog 5 (the three-way chart and what surprised you).
```

## Phase 8: Reliability add-ons

```text
Goal: graceful behaviour past capacity; measured decision on hot-key sharding.

Do
1. Add-on 1, load shedding: an adaptive concurrency limiter (AIMD on latency) in front of
   reserve; excess requests get 503 + Retry-After immediately. Metrics: limit, in_flight, shed_total.
2. Benchmark overload at 2× capacity with shedding on and off; chart admitted P99.
3. Add-on 4, hot-key sharding: first run the hot-key benchmark. If one key is not the
   bottleneck, record that in docs/DECISIONS.md and stop. If it is, split available into N
   sub-counters under the same hash tag; reserve tries a random shard and moves on when
   empty; re-run the invariant suite with N=16.

Done when
- Overload never produces timeouts, only fast 503s.
- The sharding decision is backed by a number in docs/BENCHMARKS.md.

Blog: field notes for Blog 5 ("a fast no beats a slow maybe"; "I measured before I optimized").
```

## Phase 9: Fairness and abuse add-ons

```text
Goal: a fair start and expensive cheating, in the simplest form that works.

Do
1. Add-on 2, waiting room: before starts_at, POST /sales/{id}/queue adds the user to a
   sorted set by arrival. At start, an admitter issues HMAC-signed admission tokens
   (sale, user, expiry) to batches at a fixed rate. reserve requires a valid token.
   Expose queue position over the WebSocket.
2. Add-on 3, bot defence: issue a hashcash proof-of-work challenge with the admission
   token; difficulty rises with queue depth. Add per-account and per-IP velocity limits.
3. Add bots to the k6 stampede (no PoW solving, high velocity) and measure the bot vs human success share.
4. Tests: admission order equals arrival order within each batch; invalid, expired or
   reused tokens are rejected.

Done when
- Fairness and bot-share numbers are in docs/BENCHMARKS.md.

Blog: field notes for Blog 5 (fairness as a measurable property).
```

## Phase 10: Control room, deploy and polish

```text
Goal: anyone understands the project in 30 seconds and can verify it in 5 minutes.

Do
1. Control room (docs/OVERHAUL.md §7): one page, served with embed, plain HTML + htmx +
   uPlot, no JS build step. Panels: storefront, counters (sold, held, available,
   oversold, drift, shed, bots blocked), stampede (server-side bot simulator), chaos
   (admin only, rate-limited, auto-reset). Data from /admin/stream (one snapshot/second).
   The UI computes nothing; it only displays backend numbers.
2. Multi-stage Dockerfile (distroless runtime); `make demo` starts everything, migrates,
   seeds a sale and prints the URL.
3. Deploy free: API (Fly.io or Render), Redis (Upstash), Postgres (Neon). Verify
   the demo end to end on the live URL.
4. Record a 20-second GIF: launch bots → kill Redis → OVERSOLD stays 0.
5. README rewrite: pitch, GIF, guarantees table (each row links to its test), benchmark
   charts, architecture diagram, quick start, API link, design links. Write docs/DESIGN.md.
6. Finalize the five blog posts from docs/CONTENT.md (see docs/BLOG.md).

Done when
- The live URL works for a stranger with no instructions.
- Every claim in README.md links to a test or to docs/BENCHMARKS.md.
```

---

## Phase 10 UI productization track: five workflow updates

Use these five updates sequentially after the backend contract is stable. They are
the product-quality UI workflow for Phase 10, not a new backend phase. Before the
first update, read `CLAUDE.md`, `docs/PROGRESS.md`, `docs/DECISIONS.md`, and this
section. Use the gstack skills as named: `/design-consultation` for the product
brief and visual direction, `/design-html` for the implementation handoff,
`/design-review` for visual QA, and `/plan-design-review` when reviewing the plan
before implementation. Do not invent a second design process.

### UI update 1: Product brief and visual foundation

```text
Goal: define one calm, premium visual system before writing UI code.

Do
1. Run /design-consultation in planning mode. Treat this as a public events
   storefront with a high-trust flash-sale waiting room, not an admin dashboard.
   The memorable impression should be: calm control under pressure.
2. Define the smallest surface map: event discovery, event detail, waiting room,
   reservation/payment status, confirmation, and a separate operator control room.
   Do not combine customer and operator navigation.
3. Choose one primary type family with excellent numerals, tabular figures and
   mobile readability. Add a display face only if it earns a clear role. Record
   the font names, weights, sizes, line heights and fallback stack; never choose
   fonts by trend alone.
4. Define a restrained palette, elevation model, radius scale, 8px spacing grid,
   content widths and responsive breakpoints. Prefer whitespace and hierarchy
   over cards, gradients, glass, badges or decorative chrome.
5. Produce a short DESIGN.md or equivalent handoff containing tokens, type scale,
   component principles, forbidden patterns and three realistic screen previews.

Acceptance criteria
- A stranger can name the product, primary action and trust signal in five seconds.
- Every token has a reason; no more than one primary type family and one accent face.
- The visual system works in light mode, dark mode is not added unless required.
- No UI uses gradients, glassmorphism, excessive rounded cards, decorative blobs,
  dense pill clusters or copy that sounds generated.
- The proposal passes /plan-design-review before implementation begins.
```

### UI update 2: Storefront and event detail

```text
Goal: make discovering and choosing an event feel premium, immediate and quiet.

Do
1. Use /design-html to implement the storefront and event detail screens from the
   approved foundation. Keep the page structure shallow: one header, one content
   column or intentional two-column split, one primary action.
2. Show only useful event information: image or editorial mark, title, date,
   location, price, availability state and the next action. Remove dashboard-like
   metrics from the customer surface.
3. Design loading, empty, sold-out, before-start and error states as first-class
   compositions. Use real copy and realistic event data, not lorem ipsum.
4. Make the countdown legible and accessible. It must not be the only way to know
   whether the sale is open.
5. Verify mobile first, then tablet and desktop. Preserve natural reading width;
   do not stretch content to fill the viewport.

Acceptance criteria
- The main action is visually obvious without being oversized or shouty.
- Typography, spacing and alignment remain consistent across all states.
- No screen needs nested tabs, accordions or more than one level of navigation.
- Keyboard focus, reduced motion, contrast and touch targets are correct.
- /design-review finds no AI-slop patterns, awkward spacing, fake hierarchy or
  unexplained ornament before the work proceeds.
```

### UI update 3: Waiting room, reservation and payment flow

```text
Goal: turn queue pressure into a composed, trustworthy purchase experience.

Do
1. Design the waiting room as one focused state: position, estimated progress or
   admission state, sale start, what the user can do now, and one calm explanation
   of fairness. Never expose Redis, Lua, replicas or internal terminology.
2. Make admission, proof-of-work, reservation, payment pending, payment failure,
   expiry and confirmation visually distinct but structurally consistent.
3. Keep payment in a bounded checkout step. The UI must say when payment is being
   verified and must not imply success before the webhook-backed state is final.
4. Provide recovery actions for refresh, duplicate submission, expired hold and
   failed payment. Preserve the reservation identity where the backend permits it.
5. Use restrained motion only for state change, progress and feedback. Respect
   `prefers-reduced-motion` and never animate the whole page during a sale.

Acceptance criteria
- A user always knows: current state, next action, time sensitivity and whether
  their stock is held.
- Double-clicks, refreshes and back navigation do not create visual ambiguity.
- Payment pending and payment failed cannot look like confirmation.
- The flow is understandable with screenshots alone and works at 320px width.
- A visual review passes for hierarchy, calmness, error clarity and motion restraint.
```

### UI update 4: Operator control room

```text
Goal: provide operational confidence without contaminating the customer product.

Do
1. Build a separate admin route with a compact shell and a clear live-sale view.
   Use the existing backend snapshot stream; the UI displays numbers and does not
   compute inventory truth.
2. Prioritize the few decisions an operator must make: sale state, held/sold/
   available, queue depth, admitted users, blocked bots, drift, payment failures,
   and service health.
3. Use one primary overview and progressive detail. Prefer a well-labeled table
   or small chart over a wall of cards. Keep chaos controls isolated, explicit and
   confirmation-protected.
4. Show freshness timestamps, stale-data treatment and connection loss. Never use
   green alone to signal safety or payment success.
5. Keep admin density purposeful: tighter than the storefront, but still aligned,
   readable and calm. No nested dashboard within dashboard.

Acceptance criteria
- An operator can answer “are we safe?”, “what is blocked?” and “what needs action?”
  in ten seconds.
- Oversold, drift and payment-failure states remain visually prominent without
  alarmist decoration.
- The control room is inaccessible to ordinary users and has no customer-only copy.
- Data labels, units, timestamps and stale states are unambiguous.
- /design-review passes the desktop and narrow-width layouts without adding panels.
```

### UI update 5: Polish, accessibility, performance and release review

```text
Goal: remove the last signs of a prototype and ship a coherent product surface.

Do
1. Run /design-review on every primary route and state at 320px, 768px and
   desktop widths. Compare screenshots side by side; fix issues rather than
   documenting them as accepted polish debt.
2. Audit typography: font loading, fallback behavior, weight usage, line length,
   numeral alignment, clipping and layout shift. Remove any font that does not
   improve the product.
3. Audit interaction quality: keyboard-only flow, visible focus, screen-reader
   names, contrast, reduced motion, touch targets, disabled states and error
   recovery. Test slow network and refresh during every critical state.
4. Audit performance: no unnecessary animation loop, no oversized assets, no
   layout thrashing, no client-side polling when the existing stream is enough,
   and no new dependency unless it removes more complexity than it adds.
5. Run a final product critique using /design-review, then update README screenshots,
   the UI handoff, and the release checklist. Record rejected embellishments under
   Later instead of adding them under deadline pressure.

Acceptance criteria
- The UI feels calm, deliberate and premium before any feature explanation.
- No inconsistent font, spacing, radius, color, icon or button treatment remains.
- No route contains unexplained panels, decorative metrics or nested navigation.
- Lighthouse-style checks, keyboard navigation and reduced-motion behavior pass.
- A reviewer unfamiliar with the code can complete browse → queue → reserve →
  payment → confirmation without guidance.
- The final screenshots look like one product made by one team, not assembled
  feature by feature.
```

## Product implementation phases

Run these four product phases in order. Each phase must use the UI productization
track above; do not build the next product surface before the previous one passes
its visual and behavioral acceptance criteria.

### Product phase 1: Flagship events storefront

```text
Goal: make one real event feel discoverable, desirable and trustworthy.

Do
1. Choose one flagship event with a clear name, image direction, date, location,
   price and inventory story. Do not create a grid of filler events.
2. Build event discovery and one event detail route. The detail view includes the
   sale status, countdown, stock state, price, event facts and one primary action.
3. Connect the existing sale API for live status. Show before-start, queued, open,
   sold-out, ended and error states with real copy.
4. Add reservation status to the customer journey so a user can see whether the
   item is held, confirmed, expired or awaiting payment.
5. Add queue position to the event experience without exposing implementation
   details. Keep customer navigation shallow and mobile-first.

Done when
- A stranger can discover the flagship event and understand the next action.
- Countdown and stock state are accurate, readable and not color-only signals.
- The route works at 320px, keyboard-only and on a slow connection.
- No filler pages, nested tabs, card wall or dashboard metrics appear in the
  customer storefront.
- UI update 1 and UI update 2 have passed their review gates.
```

### Product phase 2: Premium purchase experience

```text
Goal: make the waiting room and purchase journey the product's differentiator.

Do
1. Build the waiting-room screen around queue position, admission state, sale
   start, progress and a short explanation of fair access.
2. Animate only meaningful state transitions: joining, waiting, admitted,
   reserving and confirmed. Use reduced-motion alternatives for every animation.
3. Show admission and proof-of-work as a calm, understandable step. Never expose
   Redis, Lua, replicas, token internals or bot-detection jargon.
4. Add reservation status screens for held, confirmed, expired, failed and retrying
   states. Preserve the reservation identity across refreshes where supported.
5. Keep the flow to one clear action per state: join, solve, reserve, continue,
   retry or return to the event.

Done when
- Users always know their current state, next action, time sensitivity and stock
  ownership status.
- The queue feels calm rather than gamified or stressful.
- Refresh, duplicate clicks, back navigation and expired holds have clear outcomes.
- The primary flow is understandable from screenshots without a walkthrough.
- UI update 3 has passed `/design-review` at mobile and desktop widths.
```

### Product phase 3: Sandbox payment settlement

```text
Goal: prove checkout and asynchronous payment settlement without coupling payment
latency to inventory reservation.

Do
1. Add one payment-provider boundary with a sandbox implementation. Select Razorpay
   Test Mode or Stripe Test Mode after comparing webhook ergonomics, local setup,
   fees and documentation. Do not hard-code provider calls into reservation logic.
2. Keep the flow ordered: reserve stock, create a payment intent/order, show
   checkout, receive the webhook, then settle the payment saga.
3. Verify webhook signatures, persist provider event IDs, and make duplicate and
   out-of-order delivery safe. The browser response is never payment truth.
4. Design payment pending, succeeded, failed, expired and retry states. Never show
   confirmation before the backend receives and accepts the webhook.
5. Add sandbox configuration, seeded test credentials documentation and a local
   webhook forwarding path without committing secrets.

Done when
- Payment provider latency never holds the reservation request open.
- Duplicate webhooks settle exactly once and out-of-order events cannot regress a
  paid reservation.
- Payment failure and timeout release stock exactly once through the existing saga.
- No secret, provider error or raw webhook payload leaks to the customer.
- UI update 3 and the payment failure/retry states pass review.
```

### Product phase 4: Operator control room

```text
Goal: give operators a compact, high-trust surface for running one live event.

Do
1. Create an admin-only control room for creating and editing events, setting
   inventory, price, start/end times and sale status. Keep the editing flow simple.
2. Show live queue depth, admitted users, reservations by state, held/sold/
   available stock, payment status, failures, expiry activity and reconciliation
   drift from backend snapshots.
3. Add safe controls for pause, resume, close and reset only where the backend
   supports them. Require explicit confirmation for destructive or irreversible
   actions and show the resulting state.
4. Make stale data, disconnected streams, partial metrics and last-updated time
   visible. The UI displays backend truth; it never derives inventory counts.
5. Keep the operator surface separate from the storefront. Use a compact table or
   small chart where it answers a decision better than a group of cards.

Done when
- An operator can create an event and understand its live safety state in ten
  seconds.
- Queue, inventory, payment and reconciliation failures are actionable and never
  hidden behind nested panels.
- Ordinary users cannot access operator data or controls.
- Every mutation has clear success, failure, permission and stale-state handling.
- UI update 4 and UI update 5 pass the final design and accessibility review.
```

---

# Rail phases (11 to 17)

Phase 17 became the crowd of a million (`docs/RAIL.md` §21). The release moved to phase 18.

These replace the UI productization track and product phases above. The scope is `docs/RAIL.md`; section numbers below refer to it. Run one phase per session. Paste the ground rules first, with these changes:

- Read `docs/RAIL.md` too.
- The invariant is: no two active allocations overlap on a berth, and every `HELD` or `BOOKED` booking has exactly one active berth per passenger.
- Every transaction that changes a run locks the run first (§6.2). No network call happens while a lock is held.
- Start each race or defect with a failing test. Tests must also check that work happened.
- End with green checks, updated docs and a walkthrough of under two minutes.

## Phase 11: Engine core

```text
Goal: Postgres sells a whole train correctly, alone, under contention.

Do
1. Move Compose, benchmarks and proof containers to Postgres 18, matching CI.
2. Add migrations for §10 beside the old tables, with every rule in §6.3.
3. Add run-locked store functions for hold, release and expire. Each raises the run's
   revision and writes one run_events row. Add berth choice (§6.5) and server-side fares.
4. Seed the fictional train, both classes and demo runs.
5. Test each §6.3 rule with direct SQL. Test concurrent parties, repeated transitions and
   the exact expiry boundary.
6. Add a command-line rush that prints attempts, refusals and overlaps.
7. Measure the engine at rated load. Add a read-only copy of free berths only if it misses
   the target. Record why.

Done when
- Bad rows are refused by SQL alone, and concurrent runs show no deadlocks.
- Replaying run_events gives the same state as the tables.
- The old engine's tests still pass.
```

## Phase 12: Identity, waiting room and booking API

```text
Goal: a real person can hold and release berths; nobody can skip the line or act as
someone else.

Do
1. Add guest accounts, recovery, operator sign-in and the simulated OTP (§14).
2. Build the waiting room (§7). There is no booking path without admission.
3. Add the run, queue, booking and PNR endpoints and error codes (§11). Update OpenAPI.
4. Enforce opening, agent window and party size using the database clock.
5. Let the API start and serve recovery routes without Redis (§13). Warm every database
   connection before reporting ready (§6.4).
6. Add a read-only grid and the hold screens. Update DESIGN.md before the first screen.
7. Test R1, R2 and R6 to R10 against the new code.

Done when
- A lost reply followed by a retry returns the same booking.
- Restarting or flushing Redis pauses new bookings only.
- Joining early gives no measurable advantage in the queue test.
```

## Phase 13: Payments and the passenger path

```text
Goal: the first full demo. Captured money always becomes a ticket or a refund.

Do
1. Add the payment client and cmd/fakepay with its own ledger (§8.1). Refuse live keys.
2. Add orders, consent, webhooks, the worker, the poller and one settle function (§8.2).
3. Add refunds, reviews and the comparison with the provider (§8.3, §8.4).
4. Build the payment and ticket screens and their §4.2 states.
5. Test every event order, two orders at once, mismatches, both sides of the deadline and
   every payment row in §13. Cover R3 to R5.
6. Document sandbox setup and the manual checklist. Commit no secrets.

Done when
- After every fault test, our records match fakepay's ledger with nothing overdue.
- A person can book, pay and see a ticket. The Razorpay checklist has passed, or is
  recorded as not yet run.
```

## Phase 14: Waitlist, cancellation and charting

```text
Goal: freed berths go to the right person and every run closes cleanly.

Do
1. Add offers with reserved places, paid entries and promotion in the freeing transaction (§9).
2. Add cancellation quotes and refund rules. Test promotion racing cancel.
3. Add charting as one transaction. Crash it in a test and rerun it.
4. Add notifications and the remaining §4.2 screens.
5. Remove the old engine, its tables and its storefront.

Done when
- After every transaction, no waitlisted booking fits in the free berths.
- After charting, no booking is HELD, WL_OFFERED or WAITLISTED.
- No passenger is cancelled on terms they did not see.
```

## Phase 15: Live events and the rush

```text
Goal: a stranger understands the guarantee within thirty seconds.

Do
1. Add snapshots and resumable live events (§12.1).
2. Add visitor and rush runs (§12.2), then the rush screen, faults and the double-sell
   button (§12.3).
3. Record a real run and play it back on the static site, clearly labelled.
4. Meet the quality bar in §12.4. Run /design-review.

Done when
- After a disconnect, the grid matches the database, including a lost final event.
- Faults and resets never touch a visitor run.
- The comprehension test passes, or its result is recorded.
```

## Phase 16: Proof and benchmarks

```text
Goal: evidence for every claim.

Do
1. Complete the §16 suite in make verify. Missing services fail it.
2. Remove each guard in an isolated test and confirm the test goes red.
3. Run the phase 16 benchmarks. Record commands, hardware and raw results.
4. Retune or remove load shedding on the evidence.

Done when
- docs/BENCHMARKS.md separates old and new engines, and each §15 target is marked met or not.
```

---

# Product phases (18 to 29)

The scope is `docs/PRODUCT.md`; section numbers below refer to it unless another file is named. Paste the ground rules first, with the changes listed under "Rail phases". **The order of work is not the order of the numbers:**

| Step | Phases, in order | You can stop here with |
|---|---|---|
| A. Front door | done outside the phases | A repository that shows its best work |
| B. Live | 18 | One train, on a public link |
| C. Full stack | 19, 20, 21, 24 | 100 trains, coach plan, React pages, guest accounts |
| D. Depth | 22, 23, 26, 29 | Limiter, sign-in, load across trains, operations |
| E. Finish | 25, 27, 28 | PDF, landing page, extras |

Extra rules for these phases:

- **Each phase starts with its riskiest question** and answers it before the rest is built.
- **New rules get a guard** in `cmd/guards`: take the rule away and a named test must fail.
- **Migrations only add** until nothing reads the old columns. The version before must still run on the new schema.
- **Nothing is deleted** except names, email addresses and contact fields, 30 days after the journey.
- Fictional trains only. No IRCTC or Indian Railways names, data or logo. Razorpay in Test Mode only, and never under load.

## Phase 18: Live

```text
Goal: today's product on a public link, run the way a service should be.
Needs from the owner: the AWS account and the date it was opened; a new Razorpay test key and
webhook secret, entered by the owner into Parameter Store.
Read: docs/AWS.md. Reuse the Dockerfile on the local branch feat/free-deployment.

First question: can CloudFront reach a server in a public subnet that accepts nothing else?
(docs/AWS.md §4.) Answer it on the account before writing the rest.

Do
1. Budget alerts at $10, $20 and $60, before any other resource.
2. Dockerfile for ARM, non-root, built in CI. CI starts the image and asks /healthz.
3. Terraform for network, server, CloudFront, S3 and permissions, with remote state.
4. Deploy from GitHub Actions with short-lived credentials. No stored AWS keys.
5. Migrations as a locked step before the new version starts (docs/RAIL.md §15, R12).
6. CloudFront: keep /api/runs/*/status and /snapshot for one second; never cache anything
   with a session. Set TRUSTED_PROXIES and check that a made-up address header changes nothing.
7. Run a rush only while someone watches, so that the disk grows with visitors, not with time.
8. Save fakepay's ledger. Until 7 and 8 are done, /rush plays the recording and RUSH_BOTS is 0.
9. Erase passenger names and contact fields, also inside saved webhooks, 30 days after the
   journey. Keep bookings, amounts, IDs and hashes.
10. Backups to S3 with point-in-time recovery. Rehearse a restore from before a capture and
    from before a refund.
11. Alarms: double sale, unplaced payment, overdue money, site down, disk, memory.
12. Runbooks: Redis loss, webhooks off, failed refund, item in review, restore, new secrets.
13. Security headers, then /cso. Fix what it confirms.

Done when
- A visitor on the public link books, pays with a test card and sees a ticket.
- `destroy` then `apply` brings the site back, and one command returns to the version before.
- A failed migration leaves the old version running.
- The restore is timed, and the time and the data lost are written down.
- Each alarm was triggered once on purpose.
- A test proves the erasure, and the comparison with the provider still passes after it.
```

## Phase 19: Design

```text
Goal: the owner sees and approves the product before it is built.
Needs from the owner: a look at three pages on a phone and a laptop.

First question: does the coach plan (§9) read at a glance at 320 px?

Do
1. Update DESIGN.md: the line as the one idea, type, colours for light and dark, spacing,
   three motions, and the words we use. It now allows fonts we serve and motion.
2. Choose one display and one text family with open licences. Together at most 100 kB.
   Check Devanagari cover for names.
3. Make clickable pages with made-up data: trains on a route, coach plan with berths filling
   and the reason shown, ticket. Plain HTML; it may be thrown away.
4. Draw every state of each page: loading, empty, full, waitlist, queue, paused, error, expired.
5. Check contrast in both themes, and use without a mouse.
6. Ask three people, without help: "Is berth 12 free for you? Who sits next to you?"

Done when
- The owner approved the three pages. Changes asked for are listed and done.
- Every state has a picture, at 320, 768 and 1440 px.
- No state depends on colour alone.
```

## Phase 20: 100 trains

```text
Goal: the engine sells 100 trains at once, and nobody can escape a limit by changing trains.

First question: how do limits hold across trains? Bookings lock their run, so two bookings on
two trains do not see each other. Lock the account and then the address after the run, always
in that order, and count in a statement after the locks. Ending a booking needs no such lock,
because it only lowers the count. Write the failing test first: one account, 50 trains, at once.

Do
1. Schema: shared cities; trains with a number; stops with arrival, departure and day offset;
   runs per train, date and class. Keep existing runs working.
2. The seed file (§4): 100 invented trains, about 60 cities, about 12 corridors, both ways.
   Loading it twice changes nothing.
3. A daily job creates the runs of a new date, with berths only when it goes on sale. Two
   servers running it together make one set.
4. Opening times (§4): open now, featured every 15 minutes, 10:00 and 11:00 IST.
5. Caps per account and per address across runs. Decide the numbers from the seed, record why.
6. One admission budget for the system, shared by runs with people waiting (§7). Decide the
   budget by measuring, not by guessing.
7. One saved summary per run. Rebuild it only when the revision moved, at most once a second.
8. GET /api/search: from, to, date. Trains that stop at both in the right order, with times,
   fare, berths left and the time of the summary. Public and cacheable. Bad input gets a clear
   answer.
9. The public status takes a journey and answers for that journey only.
10. Look at every job that walks over runs (expiry, charting, comparison with the provider)
    with 600 runs open. One slow run must not hold up the others.
11. Measure how much disk one date takes, and write down how long the server lasts.
12. The rush screen and the double-sell button keep working on a train of their own.

Done when
- The seed test passes: 100 trains, times only go forward, no city twice, 62 legs at most,
  three trains or more between each pair of the ten biggest cities on a shared corridor.
- The random booking test runs on many trains together; no overlap, no deadlock.
- One account or address with many requests at once on 50 trains never passes its cap.
- Search answers match a plain, slow query for random routes.
- With nobody there, the database does no work for summaries.
```

## Phase 21: Berth choice

```text
Goal: berths a person would have chosen, and a true reason for each (§6).

First question: does the gain hold with uneven demand? Extend BenchmarkBerthChoice with trips
that cluster at the ends of the route, and with ages. Measure before changing the engine.

Do
1. Rewrite chooseBerths in the order of §6. Keep it one function without a database.
2. Give each berth to a person, not only to the party. Today they are matched by order.
3. Ask for wishes: lower, upper, side, none, and "I need a lower berth". Never ask why.
4. Return reasons as codes. Save them with the booking and show them before payment.
5. Say before payment when a party is split, and how.
6. Tapped berths when no queue is open. The server checks the queue, not the page. If one is
   gone, hold nothing and offer the nearest set.
7. The waitlist uses the same function and also saves reasons.
8. Try keeping whole bays for groups. Keep it only if the numbers are better.

Done when
- For random coaches, the answer is as good on rules 1 to 3 as a search of every combination.
- The same coach and request always give the same berths.
- A test checks every reason against the berths given.
- 200 people tap one berth: one holds it, and 199 get another offer or a clear refusal.
- At least 88% of groups in one bay, 97% of needed lower berths, at most 0.5 points fewer
  seat-legs sold, at most 1 ms P99 for four coaches. Misses are published.
- The numbers replace the design probe in docs/BENCHMARKS.md.
```

## Phase 22: Distributed rate limiter

```text
Goal: limits that hold for all servers together (§7).

First question: what does one check cost with a real Redis, and can it share a round trip?

Do
1. internal/ratelimit: GCRA in one Lua script, with the clock of Redis and keys that expire.
2. Several limits in one call. If one refuses, none is counted. Keys share a hash slot, or the
   doc says why a cluster is not supported.
3. One table of limits in code: route, who is counted, rate, burst, and what happens without
   Redis.
4. Without Redis: the limit in each server, as today, and stricter for sign-in. A short timeout
   and a pause after failures, so a dead Redis does not slow every request.
5. RateLimit and Retry-After headers. Look up the current text of the standard first.
6. The page counts down and tries again by itself, spread out so that all do not return at once.
7. Metrics: allowed, refused, fallback in use, time per check. No addresses in labels.

Done when
- The five proofs in §7 pass, the first with three real server processes.
- An address behind one IPv6 /64 counts once, as today.
- Every limit in the table has a guard.
- The added time per request is in docs/BENCHMARKS.md.
```

## Phase 23: Accounts

```text
Goal: real sign-in, without a wall for people who only want to look (§3).
Needs from the owner: a Google OAuth client and an email sender (SES or another). Both
secrets go to Parameter Store and .env, never to Git or chat.

First question: how does a guest become an account without losing or stealing bookings?
Write down each case before coding: new account; account that exists; two guests; a booking
that is held at that moment.

Do
1. Sessions in an HttpOnly, Secure, SameSite=Lax cookie. Check Origin on every change. New
   session ID at sign-in. Move people from the old browser storage, then delete it there.
2. A sessions table: list devices, sign one out, sign all out.
3. Google with go-oidc: state, nonce, PKCE. We compare the nonce, because the library does not.
   Only redirect to our own pages afterwards.
4. Email code: six digits, ten minutes, five tries, saved as a hash, one use. The answer is
   the same whether or not the address has an account.
5. Accounts join by provider ID, never by an address that was not checked.
6. Guests wait in the back lane while a queue is open.
7. The code at the start of a turn goes by email to signed-in people. If email is slow or down,
   say so and offer another way before the turn runs out.
8. A second factor for operators.
9. Download my data, and delete my account. Bookings stay without a name.
10. A local pretend identity provider for tests, as fakepay is for money.
11. Update api/rail.yaml, docs/RAIL.md §14 and the privacy text on the page.

Done when
- Tests refuse: wrong state, nonce, audience, expired token, reused code, foreign Origin,
  redirect to another site, and joining by an unchecked address.
- A session that was signed out cannot book.
- Joining and waiting still make no database call.
- Google down: email and guest still work. Email down: Google and guest still work.
- A security review of sign-in has no serious finding open.
```

## Phase 24: Product pages

```text
Goal: the workflow in §5, in React and TypeScript, as approved in phase 19.

First question: do the event rules survive the move? Port "apply each revision once, ask for
what was missed" first, and run the existing lost, repeated and cut event test against it.

Do
1. web/: Vite, React, TypeScript in strict mode. Look up current versions first. Few
   dependencies, each with a reason in DECISIONS.
2. `go build` works without Node, with a small stand-in page. CI and the image build the real one.
3. Types generated from api/rail.yaml. CI fails when they are old, and when the server's answers
   do not match the description.
4. Pages: search, trains, train, booking, ticket, trips. Each state has its own address.
5. Search: cities by name or code, swap, dates, recent routes. Sort and filter. When a train is
   full: waitlist, other dates, next train.
6. The coach plan, with the chart one tap away.
7. Queue, code, hold with the time left, payment, late payment, refund, each with its own words.
8. The money timeline on the ticket. Saved passengers for signed-in people, if phase 23 is done.
9. Browser tests with Playwright. Failures too: reload in every state, pay and close the tab,
   offline in the queue, hold runs out while paying, two tabs.
10. Pictures of every state at 320, 768 and 1440 px, compared in CI. axe on each.
11. The content security policy stays strict: our origin and Razorpay only.
12. Remove the old pages when the new ones pass. The recorded rush must still work without a server.

Done when
- Every state passes a browser test with a reload, at 320 px and by keyboard.
- Budgets hold in CI: at most 150 kB of compressed script before booking, main content in
  2.5 s on a mid-range phone profile, no serious axe finding.
- Five people book without help. What stopped them is written down and fixed.
```

## Phase 25: PDF, verify page and email

```text
Goal: a ticket worth keeping, that nobody can fake and nobody can take for a real one (§8).
Needs from the owner: approval of the printed ticket. Email needs the sender of phase 23.

First question: which library joins Devanagari letters correctly? Try fpdf and gopdf with real
names before drawing anything. If neither can, decide with the owner, and never print wrong names.

Do
1. Draw the ticket as approved: A4, embedded fonts, real text, readable in black and white.
2. The QR holds a link with the PNR, a key number and a signature. Its key is not the session key.
   Old tickets still pass after a new key.
3. /verify shows valid, cancelled or unknown, train and berth, and no names. Limited per address.
4. GET /api/bookings/{id}/ticket.pdf for the owner only, made on request, with a time limit.
   At most a few at once, so that PDFs cannot starve bookings.
5. Cancelled and waitlisted versions. "Not valid for travel" on every page.
6. Calendar file, with the right time zone.
7. Email after payment, from the event in the same transaction. Sent at least once; a repeat
   must not confuse. Failure never touches the booking.

Done when
- The same booking gives the same bytes, and a picture test guards the layout.
- Long names, four passengers, split bays and Hindi names fit.
- A changed code fails; a cancelled ticket says so; another user gets "not found".
- Two programs other than ours read the QR code and the text.
- PDF P99 is at most 1 s under load, and hold P99 does not move.
```

## Phase 26: Load across all trains

```text
Goal: evidence that every train works under load (§10).

First question: is the laptop still able to tell the server's limits from the load tool's?
Watch both. If the tool is the limit, say so and use fewer visitors or a second machine.

Do
1. Teach cmd/load to search, choose, book, pay and fetch the PDF, over 100 trains, with even
   and uneven demand.
2. Test visitors sign in through code that is only in a load-test build. The public image
   does not contain it, and CI checks that.
3. Run the six tests in §10: 10,000 first, then 100,000, then 1,000,000. Stop at a failure.
4. Count double sales, unplaced payments and tickets for each train, with the separate query.
5. Compare a quiet train alone and beside a rush.
6. Kill a server and restart Redis in the middle, with fakepay faults on.
7. Repeat the runs that carry a headline number three times.
8. The report: one small chart per train, all 100 on one page.
9. The same on layout C in docs/AWS.md for a day, if the credit allows. Destroy it that day.

Done when
- Every target in §10 is marked met or not. A miss gets a cause.
- 100 of 100 trains sold a ticket.
- docs/BENCHMARKS.md has the commands, the machine, the raw results and the limits.
- Laptop and AWS numbers are apart.
```

## Phase 27: Landing page and README

```text
Goal: a stranger understands the project in 30 seconds and wants to see more (§9).

First question: does the drag puzzle work on a phone and with a keyboard? If not, tap instead.

Do
1. The seven parts of §9, in that order, with real demos and real numbers.
2. Plain HTML that reads without JavaScript. The puzzle and the replay load afterwards.
3. Each number links to its test and stands beside what was simulated.
4. A picture for shared links, a title and a description.
5. README again: new pictures, the clip of the full path, a diagram of the running system.
6. A demo script of three minutes, and a recording of it.
7. A page for the interview: the five questions of §16 with links into the code. The owner
   writes the answers in their own words.
8. The first two blog posts (docs/BLOG.md).

Done when
- Four of five new people say what it does after 30 seconds.
- Main content in 2.5 s on a mid-range phone profile, and no jumps while loading.
- Every claim links to a test or a benchmark.
```

## Phase 28: Extras

```text
Goal: the features of §11 that make the engine more original. One at a time, each finished
before the next. Stop whenever the time is better spent on applications.

28a. Other choices when full
- Next train, next day, nearby city, from the saved summaries. No new load on bookings.
- Done when the suggestions match a slow query and are never full at the time of the summary.

28b. Swap for a better berth
- When a lower berth or a place in the bay comes free, offer it for a short time. Swap in one
  transaction under the run lock. The waitlist goes first.
- Done when, with offers, cancellations and charting at random, nobody is ever without a berth.

28c. Change berth on the way
- First question: write the new rule as a constraint at commit: the berths of a passenger cover
  the whole journey, without gap or overlap. If the database cannot refuse a bad ticket alone,
  do not build it.
- Offer it only when no single berth fits. At most one change, at a station with a long enough
  stop, and the whole party changes together. Say it before payment, on the ticket and the PDF.
- Done when direct SQL cannot save a gap or an overlap, the replay and the audit know the new
  rule, and the gain in seats sold is measured against today.

28d. Status page
- Real health and past incidents, served from outside the server it reports on.
- Done when it is right while the site is down.

28e. Hindi, if time allows
- Page, ticket and email. A person who reads Hindi checks it. Done when no text is cut at 320 px.
```

## Phase 29: Operate it

```text
Goal: find a problem quickly, and prove that the service survives a bad day (§16, step D).

First question: can one trace cross the webhook? The request ends before the payment arrives, so
save the trace context with the booking and link to it.

Do
1. OpenTelemetry traces from request to hold, order, webhook, settlement and ticket. Look up the
   current Go library first. No names or addresses in traces. Sample, but keep every error.
2. Two targets with alarms on how fast the allowance is used: bookings answered in time, and
   payments settled in time. Numbers from docs/RAIL.md §15.
3. One dashboard that answers: are people booking, is money settling, is the queue moving?
4. The operator console: all trains, queues, money to review, faults to switch on. Every action
   is recorded with who and when.
5. Follow a payment: one page with every step from order to ticket, for operators.
6. Deploy and migrate during a rush, with two servers. Finish requests, move live viewers over.
7. A failure day on a test copy, never on the public site: kill a server, fill the disk, stop
   Redis, cut the provider, restore the database. Write down what broke, and fix it.

Done when
- From a PNR to the failing step takes under two minutes, tried by someone else.
- No booking fails because of a deployment during a rush.
- Each failure has a short report: what users saw, how we noticed, how long, what changed.
- Each alarm links to a runbook that was followed once.
- The added time of tracing is measured.
```
