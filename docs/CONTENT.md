# Blog content

Drafts, diagrams and field notes for the five posts planned in `docs/BLOG.md`. Each post has three parts:

- **Draft:** prose that follows the structure in `docs/BLOG.md`. Text in `{{double braces}}` is a placeholder to fill from real work. Never fill one with a guess.
- **Diagrams:** Mermaid, ready to paste.
- **Field notes:** appended at the end of each phase (newest last): what happened, surprises, numbers, diagram ideas.

---

## Post 1: Seven ways my flash sale oversold

**Claim:** "Atomic" pieces don't make an atomic system; the bugs live *between* the steps.
**Status:** draft ready from the audit (2026-12-16); publish after phases 3 and 4 ship the fixes.

### Draft

**Hook**

A flash sale is a promise with a number on it: *we have 1,000 pairs, and we will sell exactly 1,000.* Sell 1,001 and someone who paid gets an apology email instead of shoes.

My flash-sale engine made that promise in bold on its README: **zero overselling**, backed by atomic Redis Lua scripts. When I audited it, I found seven ways it oversold. One of them was the job whose only purpose was to *prevent* overselling.

**TL;DR**

- Every Redis script was atomic. The system still wasn't, because the bugs lived in the gaps *between* scripts, database writes and background jobs.
- Four of the seven bugs share one root cause: a step that returns stock **without checking whether it had already been returned.**
- The fix isn't more locks. It's one state machine where every transition can happen at most once, checked by the database as well as the cache.

**Context**

The design was reasonable. Redis holds two counters per sale, `available` and `reserved`, changed only by Lua scripts, which Redis runs without interruption. Postgres stores reservations and orders. A user reserves (stock is held for 10 minutes), then confirms (stock is sold), or the hold is released or expires (stock comes back). A background job reconciles Redis with Postgres every 60 seconds.

{{diagram: architecture-before}}

Each script, on its own, is correct. Here's what happens when you put them together.

**Bug 1: the failed confirm that refunded stock twice**

Confirming runs `confirm.lua` (decrement `reserved`), then writes the order to Postgres. If the Postgres write fails, the code "undoes" the confirm by calling the *release* script, which **adds one to `available`**. But the reservation is still marked `reserved` in Postgres, and its 10-minute timer is still running. When the timer fires, the expiry job releases it *again*.

{{diagram: c1-double-release}}

One item, returned to stock twice. The next buyer gets a pair of shoes that doesn't exist.

**Bug 2: two confirms, two orders**

The confirm path reads the reservation's status with a plain `SELECT`, checks it's `reserved`, then later runs `UPDATE reservations SET status = 'confirmed' WHERE id = $1`. Two concurrent confirms (a double-click, a client retry) both read `reserved`, both pass the check, and both write an order.

{{diagram: c2-double-confirm}}

The fix is one clause: `WHERE id = $1 AND status = 'reserved'`, then check how many rows changed. The database does the check and the write in one step.

**Bug 3: confirmed and expired at the same time**

A confirm that lands as the 10-minute timer fires races the expiry job. Both read `reserved`. One sells the item, the other returns it to stock.

**Bug 4: the release button that printed stock**

`release.lua` does `available + 1, reserved − 1`, unconditionally. Two concurrent `DELETE /reservations/{id}` requests both pass the Postgres status check and both run the script. One cancellation, two items back.

**Bug 5: the safety net that oversold**

The reconciler is meant to catch drift between Redis and Postgres. It counts active reservations and orders in Postgres, computes what `available` *should* be, and writes it to Redis with a plain `SET`.

Under load, reservations keep landing between the count and the `SET`. Each one is overwritten, so Redis "forgets" that the item was taken.

{{diagram: c5-reconciler-race}}

Worse, it only counts reservations whose `expires_at` is in the future. One that has just passed its deadline but hasn't been processed yet is counted as *returned* by the reconciler, and then returned *again* when the expiry job gets to it.

The job built to prevent overselling was the one most likely to cause it, and only under exactly the load it was built for.

**Bug 6: the idempotency key that wasn't**

Idempotency means "send the same request twice and get one effect." The code checked Redis for the key, did the work, then stored the key. Two identical requests arriving together both see "no key", and both reserve.

**Bug 7: one user, all the stock**

Nothing limited how many items one user could hold. A single script could reserve the whole sale.

**The pattern**

Lay the bugs side by side and a shape appears:

| Bug | Root cause |
|---|---|
| 1, 3, 4, 5 | Stock is returned without checking it hasn't been returned already |
| 2, 6 | Check, then act, as two separate steps |
| 7 | A rule that was never written down |

Atomic scripts protect a *single* step. A purchase is a *lifecycle*: reserved, then confirmed or released or expired. Correctness is a property of the lifecycle, not of any step in it.

**The fix, in one sentence**

Model the reservation as a state machine where stock comes back on exactly three edges, and make each edge something that can only happen once, checked by Redis for speed and by Postgres as the final word. That's Post 2.

**Takeaways**

1. Audit the *gaps* between atomic operations: the reads before writes, the undo paths, the background jobs.
2. Every "undo" is a transition too. It needs the same at-most-once guarantee as the "do".
3. Push check-then-act into one statement: `UPDATE … WHERE status = … RETURNING`, or a single Lua script.
4. Background jobs see the system mid-flight. Never let them overwrite live data blindly.
5. A guarantee written in a README is a hypothesis until a test tries to break it (Post 4).

### Diagrams

**architecture-before** (alt: "Client calls a Go API that updates Redis counters, writes Postgres, and runs expiry and reconciler jobs.")

```mermaid
flowchart LR
    U[Users] --> API[Go API]
    API -->|Lua scripts| R[(Redis<br/>available, reserved)]
    API -->|reservations, orders| P[(Postgres)]
    EXP[Expiry job<br/>keyspace events] --> R & P
    REC[Reconciler<br/>every 60s] -->|reads counts| P
    REC -->|SET counters| R
```

**c1-double-release** (alt: "A failed confirm releases stock, then the expiry timer releases the same reservation again.")

```mermaid
sequenceDiagram
    participant A as Confirm request
    participant R as Redis
    participant P as Postgres
    participant E as Expiry job
    A->>R: confirm.lua (reserved −1)
    A->>P: BEGIN · UPDATE · INSERT order
    P-->>A: error → ROLLBACK
    A->>R: release.lua (available +1, reserved −1)
    Note over P: reservation still "reserved"
    E->>P: status = reserved? yes
    E->>R: release.lua (available +1)  ← second time
    Note over R: one item counted back twice
```

**c2-double-confirm** (alt: "Two confirm requests both read status reserved and both create an order.")

```mermaid
sequenceDiagram
    participant A as Confirm 1
    participant P as Postgres
    participant B as Confirm 2
    A->>P: SELECT status → reserved
    B->>P: SELECT status → reserved
    A->>P: UPDATE … WHERE id=$1 · INSERT order
    B->>P: UPDATE … WHERE id=$1 · INSERT order
    Note over P: two orders, one item
```

**c5-reconciler-race** (alt: "The reconciler counts, a reservation lands, then the reconciler overwrites Redis with a stale count.")

```mermaid
sequenceDiagram
    participant Rec as Reconciler
    participant P as Postgres
    participant R as Redis
    participant U as Reserve request
    Rec->>P: COUNT reservations, orders → expected available = 10
    U->>R: reserve.lua → available 10 → 9
    U->>P: INSERT reservation
    Rec->>R: SET available = 10   ← overwrites the reserve
    Note over R: 10 available, 9 really exist
```

### Field notes

- *2026-12-16, phase 3, Post 1:* C1 came from confirming in Redis and then compensating with an unconditional release after Postgres failed; the fix confirms Postgres first and leaves Redis untouched on that failure. C2 came from a plain status read followed by an unguarded update; the store's conditional transition makes concurrent confirms converge on one order. C4 was an unconditional Redis release; the release script checks the reservation hash state before returning stock. C6 was check-then-act idempotency; `SET`/lookup and the reserve mutation now happen in one Lua script. C7 had no per-user limit; the same script checks a user set before decrementing stock. The common lesson is that each bug crossed a state transition without owning it atomically.

- *2026-12-16, phase 5, Post 1:* The identity bug was fixed by removing every `X-User-ID`, body and query-string identity path; handlers now use a verified bearer subject, so rate limits and ownership checks cannot be spoofed. The error bug was fixed by replacing raw `err.Error()` responses with one RFC 9457 writer and typed `errors.Is` mappings. The API drift bug was fixed by checking every registered route against the checked-in OpenAPI path set in CI. The important boundary is the HTTP edge: storage errors stay internal, while clients receive stable status codes such as 401, 403, 404, 409, 410 and 429.

- *2026-12-16, audit:* found while cloning to plan the overhaul. The repo didn't even compile: `go.mod` asked for a module version that can't exist, and CI had failed on every run. The README still listed chaos-test "results". Lesson for the intro of Post 4: a claim is only as good as the test that could have refuted it.
- *2026-12-16, phase 1:* Getting it to compile took two dependency fixes and five type errors. Then the first test that had ever run failed: not on behaviour, but on **goleak**: the WebSocket hub's goroutine could never stop, because nothing in the service had a shutdown path. The linter found 31 ignored errors, and several were the compensation calls on the C1 path: when "undo" failed, nobody would ever have known. Paragraph idea for Post 1: *silent failure is how overselling hides*: the bug and the missing log line are the same bug. Diagram idea: before/after of `main` with one root context fanning out to every worker.
- *2026-12-16, phase 1 (fix):* I pushed "green" and CI went red: the race detector, which can't run on my laptop, found a data race in the WebSocket hub. Pulling the thread found four bugs, the subtlest being that `select` over separate register/unregister channels has no order, so a connection that fails instantly can be unregistered before it's registered and leak forever. The fix removed code: one goroutine, one FIFO channel, no mutex. Good short aside for Post 1 or a standalone note: *"select is random; if order matters, use one channel."* Diagram idea: two queues racing into a select vs one queue.

---

## Post 2: One state machine, enforced twice

**Claim:** use Redis as a fast gate and Postgres as the hard invariant, so neither has to be perfect.
**Status:** design final (`docs/OVERHAUL.md` §3); draft after phases 2, 3 and 5.

### Outline

1. **Hook:** "If Redis is wrong, Postgres refuses." Why one sentence replaced a lot of defensive code.
2. **TL;DR**
3. **Context:** the requirement (1,000 items, 50,000 people, one second) and why each store alone fails: Postgres alone is correct but slow under contention ({{Post 5 number}}); Redis alone is fast but not the system of record.
4. **The state machine:** the diagram; "stock comes back on exactly three edges".
5. **Gate: one Lua script per transition.** Show `release.lua` (state check → transition → counter) in under 20 lines.
6. **Invariant: the `CHECK` constraint** and the conditional `UPDATE … RETURNING`; the experiment where Redis is deliberately corrupted and Postgres still refuses ({{phase 2 field note}}).
7. **Ordering writes:** reserve goes Redis then Postgres, with compensation; confirm goes Postgres then Redis. Why the order differs.
8. **Errors are part of the API:** 409 vs 410 vs 503, and why "sold out" and "your hold expired" are different answers.
9. **Trade-offs:** two stores to run; a compensation path to test; when Postgres alone is enough.
10. **Takeaways.**

### Diagrams

**state-machine** (alt: "Reservation lifecycle: reserved, then confirmed, released or expired; confirmed becomes paid or failed.")

```mermaid
stateDiagram-v2
    [*] --> RESERVED: reserve
    RESERVED --> CONFIRMED: confirm
    RESERVED --> RELEASED: release
    RESERVED --> EXPIRED: hold timed out
    CONFIRMED --> PAID: payment ok
    CONFIRMED --> FAILED: payment failed
    note right of RELEASED: stock returns (once)
    note right of EXPIRED: stock returns (once)
    note right of FAILED: stock returns (once)
```

**two-layers** (alt: "Requests pass a Redis gate that rejects most of them fast; Postgres enforces the stock limit on the rest.")

```mermaid
flowchart LR
    U[50,000 requests] --> G{Redis gate<br/>one Lua script}
    G -->|sold out / limit / duplicate| X[fast 409]
    G -->|admitted ≈ stock| P{Postgres<br/>CHECK held+sold ≤ total}
    P -->|ok| OK[201 reserved]
    P -->|refused| C[compensate in Redis<br/>→ 409]
```

**reserve-ordering** (alt: "Reserve writes Redis first, then Postgres, and compensates Redis if Postgres refuses.")

```mermaid
sequenceDiagram
    participant C as Client
    participant A as API
    participant R as Redis
    participant P as Postgres
    C->>A: reserve (Idempotency-Key)
    A->>R: reserve.lua
    R-->>A: ok
    A->>P: UPDATE sales SET held = held+1 WHERE held+sold < total · INSERT reservation
    alt refused or failed
        A->>R: compensate.lua (at most once)
        A-->>C: 409 / 503
    else ok
        A-->>C: 201
    end
```

### Field notes

- *2026-12-16, phase 3, Post 2:* Each Redis script represents one edge in the state machine: reserve admits a hold, confirm consumes a hold, release returns a hold, and compensate undoes only a Postgres-rejected admission. Keeping the state check, counter update and reservation-hash update in one script means a retry sees the new state and does nothing. The sale ID is in every key's `{sale:<id>}` hash tag, so the keys stay together in Redis Cluster. Postgres remains the hard invariant and the store transitions remain one SQL statement each.

- *2026-12-16, phase 5, Post 2:* Errors are another state machine at the boundary: missing proof is 401, proof for another reservation is 403, a missing resource is 404, an invalid transition is 409, and an expired hold is 410. Keeping that mapping in one helper means every route tells the same story and never leaks `err.Error()`. The OpenAPI file records the routes and security scheme beside the code; a CI check makes a new route impossible to forget in the written contract.

- *2026-12-16, phase 2:* The last line of defence is one line of SQL:

  ```sql
  CONSTRAINT stock_never_oversold CHECK (held >= 0 AND sold >= 0 AND held + sold <= total_stock)
  ```

  The test that proves it uses no application code at all: `UPDATE sales SET sold = 2` on a 1-unit sale fails with `23514 check_violation`. Each transition is then a single statement whose `WHERE status = 'reserved'` both guards the state machine and makes retries harmless: a second release matches zero rows and changes nothing. Under contention, 1,000 goroutines holding 100 units ended with exactly 100 held. Postgres re-checks `held + sold < total_stock` after each row lock is released, so the losers see the new count. Paragraph idea: *"the WHERE clause is the state machine."* Diagram idea: the hold statement drawn as two boxes (UPDATE sales, then INSERT reservation) inside one atomic statement boundary.

---

## Post 3: The safety net that oversold

**Claim:** background jobs (expiry, reconciliation, events) are where correctness quietly breaks.
**Status:** design final (`docs/OVERHAUL.md` §3.3, §3.4, §3.2 outbox); draft after phase 4.

### Outline

1. **Hook:** the reconciler story from Post 1, bug 5, told from the other side: how to build a background job you can trust.
2. **TL;DR**
3. **Expiry, take 1: keyspace notifications.** Fire-and-forget pub/sub: lost on reconnect, delivered to every replica, blocked on managed Redis.
4. **Expiry, take 2: a sorted set you sweep.** Score = deadline; `expire.lua` claims and transitions in one step; any number of replicas; a Postgres backstop. Show the script.
5. **Reconciliation without overwriting:** measure drift, compare-and-set, alert. Drift is a bug report, not something to quietly fix.
6. **Events without dual writes:** the transactional outbox; at-least-once delivery; idempotent consumers.
7. **Payments that arrive twice, late or out of order:** the webhook chaos test ({{phase 4 field note}}).
8. **Trade-offs:** sweep interval vs precision; outbox lag ({{number}}).
9. **Takeaways.**

### Diagrams

**expiry-before-after** (alt: "Keyspace events can be lost or duplicated; a sorted-set sweeper claims each expiry exactly once.")

```mermaid
flowchart TB
    subgraph Before[Keyspace notifications]
        K[TTL key expires] -->|pub/sub, fire-and-forget| S1[Replica 1]
        K --> S2[Replica 2]
        S1 --> D[double release]
        S2 --> D
        K -.->|subscriber reconnecting| L[event lost → stock held forever]
    end
    subgraph After[Sorted-set sweeper]
        Z[(expiry zset<br/>score = deadline)] -->|expire.lua: claim + transition| W1[Replica 1]
        Z -->|already claimed → nothing| W2[Replica 2]
        PG[(Postgres backstop)] -.->|catches anything Redis lost| W1
    end
```

**outbox** (alt: "A state change and its event are written in one transaction; a relay publishes events afterwards.")

```mermaid
sequenceDiagram
    participant A as API
    participant P as Postgres
    participant Rel as Outbox relay
    participant WS as WebSocket / payments
    A->>P: BEGIN · UPDATE reservation · INSERT outbox row · COMMIT
    loop every 100 ms
        Rel->>P: SELECT unpublished rows
        Rel->>WS: publish (consumers are idempotent)
        Rel->>P: mark published
    end
```

### Field notes

**Field note — Phase 4:** Lossy keyspace expiry was replaced with a sorted-set claim: `expire.lua` removes each due ID once, and the Postgres backstop catches a hold whose Redis claim or follow-up write was missed. C3 was fixed by making expiry and confirm compete on the same guarded Postgres state transition; only one can leave `reserved`, so stock cannot be returned twice. C5 was fixed by replacing blind Redis counter writes with compare-and-set; a reservation that lands during reconciliation causes a retry rather than an overwrite. The outbox fixes the other crash window: the state change and event commit together, and a restarted relay republishes rows until they are marked published. Each Redis script owns one transition so its state check and counter mutation remain atomic; payment settlement uses the same conditional state-machine rule for duplicate and out-of-order webhooks.

---

## Post 4: Proving it never oversells

**Claim:** tests that check *histories* under injected faults beat tests that check outcomes.
**Status:** draft after phase 6.

### Outline

1. **Hook:** "The old README said *chaos-tested*. The code didn't compile." What would have caught that? A test that could fail.
2. **TL;DR**
3. **Level 1, invariants:** 5,000 goroutines, random operations, then check `sold + held ≤ stock` and that Redis equals Postgres. Simple, and it catches a lot.
4. **Level 2, linearizability, in plain words:** "every operation looks like it happened at one instant between its start and end." Recording a history; checking it with Porcupine. Show the model in under 20 lines.
5. **Level 3, faults:** Toxiproxy latency, resets and timeouts; `kill -9` mid-confirm; the failure-mode matrix as tests.
6. **Testing the tests:** delete the state check from `release.lua` and watch the suite fail ({{phase 6 field note: which test failed, how fast}}).
7. **Making it cheap:** `make verify`, run in CI on every push.
8. **Limits:** what this doesn't prove (formal verification, the TLA+ stretch).
9. **Takeaways.**

### Diagrams

**proof-harness** (alt: "Concurrent clients record a history through faulty proxies; the checker verifies the history and invariants.")

```mermaid
flowchart LR
    G[5,000 goroutines<br/>random ops] -->|record call/return| H[(history)]
    G --> T1[Toxiproxy] --> R[(Redis)]
    G --> API[API under test]
    API --> T1
    API --> T2[Toxiproxy] --> P[(Postgres)]
    H --> PC{Porcupine<br/>linearizable?}
    P --> INV{Invariants<br/>sold+held ≤ stock<br/>Redis = Postgres}
    PC & INV --> V[pass / fail + visualization]
```

**linearizability-example** (alt: "Two overlapping reserves on one item: exactly one may succeed for the history to be linearizable.")

```mermaid
sequenceDiagram
    participant A as Client A
    participant S as Sale (1 item left)
    participant B as Client B
    A->>S: reserve() ──┐
    B->>S: reserve() ──┤ overlapping in time
    S-->>A: ok         │
    S-->>B: sold_out ──┘
    Note over S: linearizable: some single order (A then B) explains both results
```

### Field notes

The proof suite changed the question from "did the last run look fine?" to "can any legal ordering explain every run?" Five thousand concurrent clients take different paths—confirm, release, retry, or expiry—while the final check compares Redis counters with Postgres truth and verifies that every order points to one reservation. The named failure-matrix tests keep operational promises visible: Redis failure is fast, Postgres failure is compensated, restart windows converge, duplicate requests have one effect, and overload cannot oversell. The Lua mutation sentinel deliberately treats the `RESERVED` guard as load-bearing: removing it allows a confirmed reservation to return stock, so the test suite must fail.

---

## Post 5: 50,000 users, 1,000 items: what Redis actually buys

**Claim:** measure the trade-off with three designs and one stampede, then measure what happens past capacity.
**Status:** draft after phases 7, 8 and 9.

### Outline

1. **Hook:** "Why not just lock the row?" is the first question in every review of this design. Here is the answer, with numbers.
2. **TL;DR:** {{three bullets with numbers from docs/BENCHMARKS.md}}
3. **The setup:** hardware, versions, the stampede shape, three runs and the median ({{conditions}}).
4. **Three designs:** `SELECT … FOR UPDATE`; conditional `UPDATE`; Redis gate plus Postgres. Chart: throughput and P99 ({{chart}}).
5. **What surprised me:** {{phase 7 field note}}
6. **Past capacity:** with and without load shedding; "a fast no beats a slow maybe" ({{chart}}).
7. **Measure before you optimize:** the hot-key experiment and the decision it led to ({{phase 8 field note}}).
8. **Fairness and bots are measurable too:** out-of-order admissions and bot vs human success share ({{numbers}}).
9. **Limits:** single region; one machine; synthetic traffic.
10. **Takeaways.**

### Diagrams

**benchmark-setup** (alt: "k6 drives a stampede against three interchangeable inventory implementations on the same hardware.")

```mermaid
flowchart LR
    K[k6<br/>50,000 VUs<br/>constant arrival] --> API[API]
    API --> I{Inventory}
    I --> A[Postgres<br/>SELECT FOR UPDATE]
    I --> B[Postgres<br/>conditional UPDATE]
    I --> C[Redis gate<br/>+ Postgres invariant]
    API --> M[Prometheus] --> CH[charts in docs/img]
```

**load-shedding-loop** (alt: "An adaptive limiter raises its limit while latency is good and halves it when latency rises.")

```mermaid
flowchart LR
    Req[request] --> L{"in_flight below limit?"}
    L -->|no| S[503 + Retry-After<br/>immediately]
    L -->|yes| W[serve]
    W --> M[measure latency]
    M -->|good| Up[limit + 1]
    M -->|too slow| Down[limit × 0.5]
```

### Field notes

Linearizability is useful here because the Redis script and the Postgres transition are each atomic, but the application call spans both systems. The proof records invocation and return timestamps, then asks Porcupine whether one sequential history explains the overlapping reserve calls. A failed history is saved as HTML rather than reduced to a count, which makes the exact ordering reviewable.

For the benchmark, I kept the question deliberately narrow: what does the Redis gate buy compared with two Postgres-only reserve paths? On the hosted runner, the conditional Postgres update reached 5,710.73 ops/s, while row locking reached 2,186.32 and Redis plus Postgres reached 2,270.38. The surprising result is that Redis did not win this small reserve-only benchmark; its extra state-machine and outbox work made it comparable to the row-lock path. Under the 50k-arrival stampede, the runner completed 5,889.50 iterations/s at 140.45 ms P50 and 470.59 ms P99, with 441,537 dropped iterations and zero oversold checks. That is a capacity result, not a claim that the service sustained the offered rate.

The sustained run answered a different question. At 2,000 offered iterations/s for ten minutes, with four out of five iterations reserving and one out of five reading sale state, the service completed 1,200,001 iterations at 1,983.44 iterations/s. The final stock invariant passed, and no reserve request returned a server error. Goroutines climbed from startup to about 1,030 and then stayed flat; resident memory also reached a plateau instead of growing without bound. The useful lesson is to keep the process samples beside the latency numbers: a good P99 without resource evidence is only half a reliability result.

The charts are generated by `make charts` from `benchmarks/data.csv`, so the PNGs are derived artifacts rather than hand-edited screenshots. The overload chart compares the admitted-request P99 with shedding on and off.

## Phase 8 field note

The first reliability add-on is deliberately small: reserve requests enter an AIMD concurrency gate, not an unbounded queue. At 4,000 arrivals/s, the hosted run admitted requests at 116.71 ms P99 with shedding enabled, while the no-shedding control measured 82.57 ms. That is not a claim that shedding always lowers admitted latency; its guarantee is bounded work and fast rejection. Shed responses measured 138.75 ms P99, all checks avoided unexpected server errors, and the final inventory invariant stayed clean. The 16-key comparison was 3,809 ops/s versus 2,833 ops/s for one key, but it also changes Postgres contention, so Redis sharding stays out until a Redis-isolated measurement exists.

## Phase 9 field note

Fairness is a queueing property, not a promise hidden in a handler. Users join a Redis sorted set before a sale starts; every replica's one-second admitter removes the first ten and gives each a short-lived HMAC token containing the sale, user, expiry, challenge and proof difficulty. The reserve path accepts that token once, and the consume step is a Redis compare-and-delete, so a duplicate request cannot spend it twice. Queue depth raises proof difficulty, while separate account and IP buckets make high-velocity automation expensive without adding fingerprinting. The k6 scenario deliberately sends half its users without solving the challenge. Hosted run `50008533371` recorded 10/20 successful human attempts (50%) and 0/21,760 successful bot attempts (0%), with all 21,782 bounded-response checks passing. A zero difficulty is still serialized explicitly; otherwise a client can mistake an omitted field for an incomplete challenge.

## UI productization field note

The storefront only started to feel alive when the event had a reason to exist. Asha Rao's homecoming gives the queue a human question—will I be in the room when the first note lands? The film premiere and the tiny recording night are supporting stories, not a grid of interchangeable cards. That distinction keeps the page editorial and calm: one event to enter, two events to imagine. Diagram idea: a single hero story branching into two small horizon cards, with the live reservation path kept on its own rail.

The anti-slop pass removed the easiest visual shortcuts: gradient blocks, event initials and a made-up doorway illustration. In their place is a stage mark built from the artist's initials and a programme list that reads like a real venue handout. The lesson is simple: specificity should come from sequence and language, not from adding more decorative components. Diagram idea: compare a tiled event grid with one vertical programme sheet and mark where the eye knows what to do next.

The next pass borrowed the useful parts of a going-out platform without copying its surface: city first, a short category rail, search by intent and a clear path from discovery to one event page. Merchandise is deliberately a small bag preview, not a second commerce system. The local concert, cinema and product images make the page feel like a real programme while the event route still hands inventory to the flash-sale engine. Diagram idea: Mumbai → category → event story → reservation, with merch as a separate side path.

Demand needs a sentence, not a red badge. “The room is moving” connects the sold-through signal to Asha Rao's return, while “filling now” avoids pretending the static discovery page knows an exact inventory percentage. Once the component reads from the sale endpoint, the label can become live evidence without changing its shape. Diagram idea: event story → demand context → queue, with the evidence boundary marked between editorial copy and backend stock.

The primary story is now a football night because the social promise is instantly legible: the match is better when the whole room reacts together. The complimentary fan kit gives that story a physical aftertaste without turning the page into a store. Asha Rao moves to the secondary slot, and the title is split into artist and tour name so the hierarchy survives narrow screens.

The first football visual was wrong: it showed a basketball on a court. That kind of mismatch breaks trust faster than a spacing bug. Replacing it was only half the fix; the feature also needed a bounded two-column composition so demand copy did not turn the event into a tall promotional stack. Diagram idea: image anchor on the left, event facts and demand signal on the right, one controlled collapse at mobile.

The waiting room turned the state machine into a customer journey. The important
detail is not the queue number itself; it is the sentence beside it: what is
happening, what the user can do now, and whether stock is held. Reservation
identity and idempotency survive refresh in the browser, but payment still stays
pending until the owner-checked backend status becomes paid. Diagram idea: a
single state rail—waiting, admitted, held, pending, paid, failed or expired—with
only one action attached to each node.

The first foundation decision was to resist the usual event-site catalogue. One
flagship event gives the interface something real to say: a date, a place, a
price, a remaining-stock sentence and one next action. IBM Plex Sans handles the
editorial copy and IBM Plex Mono is reserved for queue and reservation numbers,
so operational data reads as evidence instead of decoration. The useful design
constraint is that every customer state has one action; the queue explains its
fairness beside the position instead of hiding it in help copy. Diagram idea: a
single vertical state rail from discovery to waiting room to reservation to
confirmation, with the operator surface drawn as a separate lane.

The first implementation keeps the UI inside the Go binary. That is intentionally
unfashionable: there is no second dev server, no invented stock state and no
client-side inventory calculation. The event detail fetches the existing sale
payload and only changes its copy between opening soon, paused, open, sold out,
ended and unavailable. The surprise is that a polished surface can stay small
when the hierarchy is decided first. Diagram idea: one request from the browser
to the sale endpoint, branching only into truthful status compositions.

GitHub Pages adds a useful staging seam without pretending to be production. The
workflow copies the embedded assets into a Pages artifact, rewrites only the
static asset paths, and leaves API origin as an explicit query parameter. That
means a reviewer can judge typography, spacing and empty/error states from a
public URL, while stock and sale status still come only from the Go service.

The implementation order is deliberately product-shaped: first one flagship event, then the queue and purchase journey, then asynchronous sandbox settlement, then operator controls. This avoids the common failure mode of building a dashboard before there is a compelling customer experience. The payment boundary is a seam, not a screen hierarchy; customers only see pending, succeeded and failed states.

The next product decision is not “add more components”; it is to make the flash-sale engine feel like one calm events product. The workflow is split into five gates: visual foundation, storefront, waiting-room and payment flow, operator control room, then final polish. The useful constraint is separation: customers need confidence and one next action, while operators need evidence and controls. Typography, spacing, state design, keyboard flow and reduced motion are acceptance criteria rather than post-launch cleanup. The design-review gate explicitly rejects decorative gradients, glass panels, dense pill clusters, unexplained metrics and nested dashboards because they add noise without improving trust. Diagram idea: two parallel lanes—customer journey and operator journey—meeting only at the shared state machine.

Field note: the football image was technically inside a grid, but the old split feature made it feel cropped and stretched because the media column inherited a 27rem minimum height. The fix was deliberately small: keep the football-specific asset, stack the feature vertically, and give the image short desktop and mobile aspect ratios with a max height. The story now reads in the intended order: matchday image, event, then the high-demand signal.

Field note: Playwright exposed a second mismatch that static CSS inspection missed. The discovery hero's image was short, but the adjacent headline made the grid row tall, leaving a large dead area beneath the image. The better editorial decision was to remove that duplicate image from the hero and let the football photograph lead the featured event card below, where its portrait composition has a job to do.

Field note: the operator screen is deliberately a different room, not a darkened copy of the storefront. It starts with one admin access action, loads the existing sale snapshot, and gives every unavailable operational signal a dash plus its source state. That restraint matters: an empty queue metric is safer than a polished lie while `/admin/stream` is still being built. Diagram idea: storefront and control room as separate lanes sharing only the backend snapshot contract.

Field note: the final UI pass found that the control room needed a real backend seam before it could claim to be live. The new admin snapshot returns the sale and service health from the existing read path, while queue, bot, drift and payment fields remain null until their producers are wired. The browser now renders the contract directly, respects reduced motion, and keeps the static deployment routes explicit for Pages and Vercel.
Field note: the first Pages operator login failure looked like an auth bug, but the browser was calling a static host with no Go API behind it. The UI now names that boundary plainly and gives the API-origin recovery path. The lesson is product-shaped: deployment topology is part of error copy when a screen depends on a separate service.
Field note: the first static-host fix handled 404, but Vercel's catch-all returned 405 for the missing POST route. Checking the actual response instead of guessing from the browser copy caught the difference. The recovery message now covers both static-host behaviors and points to the API origin.

## Rail scope field note (Posts 2 and 5)

The pivot started as a UI question and became an inventory question. A flash sale asks "is the counter above zero?" A train asks "is this berth free between these two stations?" The useful surprise was how short the database rule is: one exclusion constraint accepted adjacent journeys and rejected overlapping ones in a local PostgreSQL 18 probe.

The first design put a berth map in Redis in front of Postgres. Reviewers broke it on paper: a late "free" could clear someone else's berth, and an undo could erase a promotion. Then a probe broke the fallback too. With 32 clients, the constraint alone managed about 18 operations/s and about 64 deadlocks, because two buyers can each insert a row and wait on the other. Locking the run first gave about 980 operations/s with a fuller transaction and no deadlocks. The simpler design was also the faster one.

A correction worth including: we first read our old benchmark as "Postgres beats Redis" (5,711 against 2,270 ops/s). It was not a fair test. The Postgres version only updated a counter, while the Redis version created full reservations.

Diagram ideas: one berth as a timeline with two passengers; expiry and payment racing, with the refund branch.

## Engine core field note (Posts 2 and 5)

The first full rush was correct and too slow: at 100 holds a second, P99 was about 600 ms, although one hold took 6 ms. The obvious guess was round trips. Batching them made each trip about 3.5 times cheaper in isolation, and the rush got slower anyway. The real cause was in the query plan: 0.7 ms to run, 6.9 ms to plan. Every pooled connection was new, and each planned its queries while holding the lock that everyone else needed. Warming the connections brought P99 to about 8 ms.

That also removed the reason for a Redis cache. The lesson: a lock multiplies the cost of whatever happens inside it, so look there before adding a layer.

Diagram ideas: a queue at one lock, with a cold connection at the front; the same queue warm.

## Waiting room field note (Posts 3 and 6)

The old queue popped people off a list and handed them tokens. The new one removes nobody: a line moves along the list at a fixed rate, and your turn has come when it passes you. The line only moves when someone asks where they stand, so there is no worker that can crash.

Two details needed care. A quiet minute must not save up a hundred admissions a second for the next burst, so the line stops at the last person. And when someone who missed their turn rejoins, their old place must also leave the count, or a stranger skips ahead.

Fairness is testable. With 2,000 people joining before opening, the first half and second half ended up with average places 0.8 standard deviations apart. In arrival order it would have been 39.

Diagram idea: people in a row, the line passing them, a latecomer at the end.

## Payments field note (Posts 4 and 5)

The hard part of payments is not paying. It is that four sources tell you about the same payment, in any order, some twice and some never. We stopped trying to order them. Each one ends in the same function, which locks the train, looks at the booking and decides once per payment ID.

The rule for late money fits in one sentence: it buys the ticket if the berth is still held at the moment we process it, and goes back otherwise. The time the provider reports does not matter.

Our own tables cannot show money we never heard about. So the test provider keeps its own ledger, and the test asks it, not us. With 72 passengers and every fault switched on, the money it kept was exactly the fares of the tickets.

Surprise: the fault test passed, and still showed a gap. A berth can be held while its mismatched payment has been refunded. The engine was right, but the page offered a Pay button that could not work.

Diagram idea: four arrows (webhook, poll, browser, comparison) into one box, and three out (ticket, refund, review).

First contact with the real sandbox: the documentation says a repeated receipt is refused, and Test Mode accepted it. A new order was also missing from the provider's own list for a short time. Nothing broke, because neither was the only safeguard, but our fake provider had copied the documentation instead of the behaviour.

### Field note: the waitlist

A freed berth has two people who want it: the one at the top of the waitlist, and whoever clicks next. If freeing and promoting are two steps, the second person can win. So they are one transaction, and the promotion lives in the function that every change goes through.

"First in line" is not quite the rule. A family of four at the front would block a single traveller behind them for hours, so a party that does not fit is skipped. The rule we test is easier to check: after any change, nobody waiting would fit in the free berths.

Cancelling hides a trap. While you read "you get your money back, minus 60 rupees", you may be promoted, and a confirmed ticket has no refund. So the button sends back the terms you saw. If they are no longer true, nothing happens and you see the new ones.

Surprise: the race test passed, but the cancel almost always won, so it proved half of what it claimed. It now makes each side start late in turn, and fails if it does not see both results.

Diagram idea: two passengers and one berth, with the stale quote bouncing back.

### Field note: showing a zero

"0 double-sold" on a dashboard proves nothing. It may only mean that nobody tried. So each zero on the rush screen stands beside its volume, and one button lets a stranger try to break it. The button skips all our Go code and inserts a second passenger directly. The answer on screen is the text Postgres sent.

We asked the same of our payment count. Our own table can only list payments we know about, so counting from it always gives zero lost. Now the bots write down what they paid, and the page compares the two lists.

Surprise: the first version of the chart hid the whole idea. Two tickets on one berth touched each other and looked like one black bar. A gap of four pixels fixed it.

Another surprise: the last event is the hard one. If any other event is lost, the next one shows a gap. After the last event there is no next one. So a heartbeat names the latest number, and the browser notices that it is behind.

Diagram idea: numbered events 41, 42, 44 with a gap, then a heartbeat that says 45.

### Field note: can your tests fail?

We wrote a command that takes one guard out of the code and expects a red test. It does this 46 times.

Surprise: one test passed without its guard. The queue has a rule that a quiet spell must not save up turns. Without the rule nobody got in at all, and the test only checked that not too many people did. A test for "not too many" also needs "but some".

Another surprise: a clever way to pick berths sold 89.93% of the train, and the simple way 89.79%. We had been about to write that it sells more. What it does do is keep families in one bay: 84% against 66%.

Third: a crowd of bots with two addresses took half the berths in a trial. Our limit counted unpaid holds, and these bots paid.

Diagram idea: a wall of 46 bricks, one pulled out, an alarm next to it.

### Field note: ask what the connections wait for

The first hosted load test sold nothing twice and failed no request, but one hold in a hundred took 3 seconds. The target was half a second.

We guessed the stand-in Redis on the laptop, and were wrong. Then we sampled what each database connection was waiting for, twice a second. All 20 waited for the disk, because every new guest account did. We let accounts skip that wait. Then the samples showed the next line: holds waiting for the lock on the train, held by transactions waiting for our own server. One round trip less under the lock fixed that.

Numbers: hold P99 went from about 3 s to between 60 and 354 ms.

Surprise: the same code measured 4.6 s on one machine and 0.1 s on another. One good run proves nothing.

Second surprise: without the queue nothing broke, but 88 bots and 2 people got berths.

Diagram idea: twenty tills, all waiting for one receipt printer.

### Field note: a million people, nothing stored

Most of the load in a queue is people asking "is it my turn yet?". If everyone can work out their own place, nobody has to ask us.

Numbers from a simulated draw, a million visitors with a tenth of them bots: without a limit bots win 10% of the first places. With 4 places per address they win 0% from 20 addresses, 0.4% from 1,000, 4% from 10,000 and 10% from 100,000. So the limit does not stop bots; it makes them buy addresses.

The price: honest people who share an address win about a fifth as often as others.

Diagram idea: a curve of addresses bought against places won.

### Field note: a fair draw is not a fair sale

We gave a crowd random places, proved the draw fair over a million tickets, and wrote that bots with as many addresses as people would win as often as people. Then we measured it. A tenth of the crowd took 45% of the holds.

The draw was fine. But a turn is a race: the bot books in milliseconds, and the person is still reading the code. The train was full four seconds after opening.

The fix is ten quiet seconds at the start of each turn. Bots fell to 22%.

Diagram idea: two people through the same door at the same moment, one on a motorbike.

### Field note: the crash that was not the load tool's fault

At 100,000 visitors the load tool crashed: a ticket was in lane 169, and there are two lanes. It would have been easy to add a check and go on.

The server log had stranger lines. A number could not be read because it was "0:0 1798134283602", which is somebody's turn. Replies from Redis were going to the wrong people.

It was a known defect in a client library we had not upgraded, and it needs a slow Redis to show. Our stand-in Redis was slow for a silly reason: it walked through every key ten times a second. The silly bug found the serious one.

Then the scanner found ten more known holes, all in our Go version.

Diagram idea: a row of post boxes, every letter one box to the left.

### Field note: people who leave keep their place

Nothing is stored about people who wait, so nothing says that they have left. The line then moves through a million empty places at 100 a second. The last person with a chance would wait 2.8 hours, alone.

So the line watches how many turns are used. Below half, it doubles its speed every ten seconds.

Diagram idea: an airport queue with ropes and nobody in it, and one person walking the whole zigzag.

### Field note, 2026-12-25: what $120 of AWS buys
For the build and launch post.
- The usual production layout in Mumbai is about $113 a month. The NAT gateway alone is $41, about as much as the load balancer and both servers together ($39).
- Surprise: CloudFront's private link wants a private subnet, a private subnet has no way out, and the payment provider has no IPv6. Three sensible choices that do not fit together.
- Two price blogs disagreed about Mumbai. AWS publishes the full price list without an account.

### Field note, 2026-12-25: the engine that never asked your age
For the inventory post.
- The engine could prove that no berth was sold twice, and could still give a passenger of 70 an upper berth beside a free lower one. Correct is not the same as good.
- A trial put groups together more often (83.9% to 88.8%) and gave lower berths to nearly all who needed one (at most 78.1% to 98.3%). The price was 0.2 points of seat-legs sold.
- Diagram idea: the same party in the same coach, placed by both rules.

### Field note, 2026-12-25: the best part was behind the worst door
For the launch post.
- A reviewer's first line, the GitHub description, still described an engine that had been removed.
- The recorded rush was online, and the README did not link it.
- Lesson: review the first two minutes with the same care as the locks.

### Field note, 2026-12-25: one lock per train is not enough for a hundred
For "One berth, two passengers".
- The limit per person was safe because every booking locked its train first. With two trains there are two locks, and both bookings can pass the same limit.
- Found by writing the brief for the phase, before any code.
- Diagram idea: two lanes, two trains, one person, both counting five.

### Field note, 2026-12-25: the same berth, drawn twice
For "One berth, two passengers".
- A seat map cannot show this product honestly: a berth is not free or taken, it is free *for you*. The plan colours each berth for your stretch, and a thin line inside it shows the whole route.
- A first redesign in yellow looked like every other generated page and was thrown away. The original look came from the subject, a printed reservation chart, and that is why it stayed.
- Diagram idea: one berth button enlarged, with Asha's part, Ravi's part, and the gap that is yours.

### Field note, 2026-12-25: the database that remembered an empty table
For "One berth, two passengers".
- Holds over 100 trains got slower with every repeat: 650, 447, 278 a second. It looked like noise.
- Every hold was reading the whole table of berths, 3.3 billion rows in all. The index was there. The plan had been made while the table was empty, when reading all of it is the best idea.
- One `ANALYZE` after adding berths: 1,411 to 1,628 a second.
- Lesson: a benchmark on a new database tests the first minutes of a release, and those matter.
- Diagram idea: a librarian who learned the job on the day the library had one book.

### Field note, 2026-12-25: a fair share that was not
For the queue post.
- A hundred trains must share one budget. The first version gave each its part when somebody looked. Looked at in turn, each run believed it was nearly alone.
- The fix is a clock that all runs share. Each remembers where it stood and takes the difference.
- Afterwards one of our guards could be removed and its test stayed green. The new design had moved the danger to another place, and the test still watched the old one.

### Field note, 2026-12-25: what kindness costs
For the inventory post.
- Lower berths for people who need them went from 38% to 98.5% with 150 parties. The price was 0.16 points of seat-legs sold.
- It is not better everywhere: when journeys cluster at the ends of a route, the old rule kept 2 to 3 points more groups together. We publish that row too.
- Two hundred people tap one berth: one holds it, 199 get an offer of the nearest free one.
- Diagram idea: one bay from the side, with a reason written on each berth.

### Field note, 2026-12-25: the guest who signs in with a berth in hand
For a post about accounts.
- Signing in looks like a form and is a data migration: holds, tickets, messages and a place in a queue belong to someone who is about to stop existing.
- Moving bookings takes the same locks in the same order as booking. A test signs in while bookings arrive, and none stayed behind.
- "Verified email" from Google does not mean that this person owns the address today. We join accounts only for gmail.com.
- Diagram idea: two people with the same company address, a year apart.

### Field note, 2026-12-25: delete my account, and the copy nobody thought of
For a post about accounts.
- Names, addresses and devices were gone after deletion, and a test proved it. The test looked at the tables we had thought of.
- The review asked where else an email could be. Payment webhooks carry what the payer typed at checkout, and we kept every one for good.
- We now drop the body when it is applied. Data we do not have needs no deletion.

### Field note, 2026-12-25: zero divided by zero is right now
For the queue post, or one about moving a page to React.
- The page waits longer when more people are ahead: people divided by speed. A slow line reports its speed as 0. With nobody ahead that is 0/0, and a browser treats "not a number" milliseconds as none. The page asked about 13 times in 200 ms until the rate limiter stopped it.
- The old page had the same line. Nobody saw it, because the screen looked right. A browser test found it through a refused request.
- Every browser test now fails if the server ever answers "too many requests".
- Axe called a green word on a green button "incomplete", not wrong. A person looking at the pictures saw an empty button. Our test now treats that as a failure.
- A test for "guests cannot save passengers" stayed green without the rule: its guest had no row in the database, so nothing could be saved anyway. The guard run showed it.
- Diagram idea: one booking, with a reload arrow on every state.

### Field note, 2026-12-26: three servers, three times the guesses
For a post about limits, or the one about Seki.
- A limit of 5 guesses at a recovery code, kept in each server's memory, let 15 of 30 through with three servers. Counted together it let 5 through.
- With Redis stopped, 60 of 60 reads went on, and 6 of 30 guesses came through: each server alone, at half its limit.
- Being the first user of our own service was worth more than reading its guide. The install command fetched a version without the SDK, a required setting was not described as such, and the SDK pulled newer database and metrics libraries into this project. The SDK is now a module of its own, and the diff of `go.mod` is a few lines.
- A service that hangs is worse than one that is down: each request would wait for the whole timeout. The server now asks again only after a second.
- Diagram idea: three servers with a bucket each, then one bucket for all three.
