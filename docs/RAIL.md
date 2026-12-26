# Tatkal engine: production scope

> **The promise:** no berth is ever sold twice on the same stretch of track, every captured payment ends as a ticket, a waitlist place or a refund, and anyone can watch both hold during the opening rush.

**Status: final scope, version 2, 2026-12-24.** Phases 11 to 15 are built: live events and the rush screen (`internal/rush`, `/rush`), the engine core with waitlist, cancellation and charting (`internal/booking`), accounts, waiting room, API and page (`cmd/api`), and payments (`internal/cashier`, `cmd/fakepay`). The Razorpay sandbox checklist is partly run (`docs/PAYMENTS.md`). `docs/PROGRESS.md` tracks the rest.

This is the source of truth for phases 11 to 17. It replaces `docs/OVERHAUL.md` §3.1 to §3.4 and §3.6 for the rail engine, plus §5, §7, §9 and the Stripe line in §10. The principles in §8 there still apply. Prompts are in `prompt.md`. Version 2 follows three independent reviews; §19 lists what changed.

Targets are labelled as targets. Published measurements live only in `docs/BENCHMARKS.md`.

**Contents**
1. [Product](#1-product)
2. [Scope](#2-scope)
3. [Railway rules](#3-railway-rules)
4. [Passenger workflow](#4-passenger-workflow)
5. [Booking state machine](#5-booking-state-machine)
6. [Inventory engine](#6-inventory-engine)
7. [Waiting room](#7-waiting-room)
8. [Payments](#8-payments)
9. [Waitlist, cancellation and charting](#9-waitlist-cancellation-and-charting)
10. [Data model](#10-data-model)
11. [API](#11-api)
12. [Live events and UI](#12-live-events-and-ui)
13. [Failure matrix](#13-failure-matrix)
14. [Security and privacy](#14-security-and-privacy)
15. [Operations](#15-operations)
16. [Proof and benchmarks](#16-proof-and-benchmarks)
17. [Existing defects](#17-existing-defects)
18. [Phases](#18-phases)
19. [Review record](#19-review-record)
20. [Open decisions](#20-open-decisions)

---

## 1. Product

Tatkal is Indian Railways' last-minute quota. It opens at a fixed time and sells out quickly. The Ministry of Railways has said bots made up [as much as 50% of login attempts](https://pib.gov.in/PressReleasePage.aspx?PRID=2133796) in the first five minutes.

A berth is harder to sell than a flash-sale item, because it is not one unit: one berth can carry one passenger from A to B and another from B to D. The engine must prove that no two tickets overlap on a berth, not only that a counter stayed positive.

**What this is:** a public sandbox built to production standards. Payments are test payments and the train is fictional. **What it is not:** a service for real passengers. That would need a real identity provider, a live payment account and legal review. It uses no IRCTC or Indian Railways branding, data or endpoints.

## 2. Scope

**Changed on 2026-12-25:** the owner approved [`PRODUCT.md`](PRODUCT.md), which brings in train search, about 100 fictional trains, real sign-in, email and a PDF ticket. The table describes what is built today. Everything else in the right-hand column stays out.

| In | Out |
|---|---|
| One fictional train, several dates, two classes (3A and SL) | Train search and connections |
| Tatkal quota | Other quotas, Premium Tatkal |
| Leg-based berth allocation | RAC and shared berths |
| 1 to 4 passengers per booking | More than one active booking per user per run |
| Razorpay Test Mode and a local payment fake | Live payments; live keys are refused at startup |
| Paid waitlist, promotion, cancellation, charting | Refund claims (TDR), train cancellation |
| Guest identity with a simulated OTP | Aadhaar numbers or any government ID |
| In-app notifications | Email and SMS |

**Known simplifications,** also stated in the README:
- A booking is confirmed or waitlisted as a whole. Real systems can confirm part of a party.
- Fares use a fictional distance table, without GST or convenience fees.
- The OTP is simulated and is checked at the start of a turn, before berths are held, so it does not use up hold time.
- The waiting room is our own design, not a railway feature.

## 3. Railway rules

Every rule is configuration. The official pages could not be opened on 2026-12-24, so most rows rest on search results or secondary sources. **A row marked "confirm" is labelled "demo rule" in the UI until it is checked against an official document.**

| Rule | Value | Source and confidence |
|---|---|---|
| Opening time | AC 10:00 IST, non-AC 11:00 IST | [Wikipedia](https://en.wikipedia.org/wiki/Tatkal_scheme), [pnrstatus.io](https://pnrstatus.io/guides/tatkal-tqwl-explained) |
| Opening day | One day before the train leaves its **origin** | Wikipedia; confirm |
| Party size | At most 4 | [Lok Sabha answer, 2012](https://eparlib.nic.in/bitstream/123456789/624203/1/125111.pdf), seen in search only |
| Tatkal charge | 30% of base fare for 3A and SL, within limits | Same answer; confirm |
| Charge limits | SL ₹100 to ₹200, 3A ₹300 to ₹400 | [Paytm](https://tickets.paytm.com/trains/tatkal-railway-reservation), seen in search only; confirm |
| Reselling a later leg | Allowed until charting | [Copy of the Tatkal rules](https://www.scribd.com/doc/48424970/Tatkal-Scheme), found by a reviewer in search only; confirm |
| Verified identity and OTP | Needed for online booking | [2025 circular](https://indianrailways.gov.in/railwayboard/uploads/directorate/traffic_comm/Comm_Cir_2025/CC%2008%20of%202025.pdf), seen in search only |
| Agents | Blocked for the first 30 minutes | Same circular; some outlets say 10 |
| RAC | None in Tatkal | pnrstatus.io; confirm |
| Confirmed ticket cancelled by passenger | No refund | Several secondary sources agree |
| Waitlisted ticket cancelled, or unconfirmed at charting | Refund minus ₹60 per passenger | Sources disagree on the deduction; confirm |
| Chart time | 8 hours before departure; 21:00 the previous day for 05:00 to 14:00 departures | [ThePrint](https://theprint.in/india/now-reservation-charts-at-9-pm-for-next-day-5-am-2-pm-trains-8-hours-in-advance-for-others/2677685), found by a reviewer; other sources say 4 hours; confirm |

## 4. Passenger workflow

```mermaid
sequenceDiagram
    autonumber
    participant P as Passenger
    participant A as API
    participant D as Postgres
    participant Z as Payment provider
    P->>A: Save passengers and journey, verify OTP
    P->>A: Join waiting room
    A-->>P: Admitted at or after opening
    P->>A: Book (one tap)
    A->>D: Lock run, choose berths, save booking
    A-->>P: Berths, fare, pay-by time
    P->>A: Accept refund terms, pay
    A->>Z: Create order
    P->>Z: Pay in Checkout
    Z-->>A: Signed webhook
    A->>D: Lock run, settle, issue PNR
    A-->>P: Ticket
```

### 4.1 Time limits

All deadlines use the **database clock**. Values are defaults in configuration.

| Limit | Default | Rule |
|---|---|---|
| Admission | 5 min | Time to book once admitted; then rejoin |
| `pay_by` | Hold + 8 min | Shown as the countdown. No new payment starts in the last 60 s. |
| `hold_expires_at` | `pay_by` + 2 min | Hidden allowance for slow confirmations. Expiry may not run before it. |
| Last new hold | 10 min before charting | Every hold ends before the chart |

**One rule decides a late payment:** if the capture is processed while the booking is still held, it counts; otherwise it is refunded. The time the provider reports is recorded but does not decide.

### 4.2 What the passenger sees

| State | Headline | Money | Main action |
|---|---|---|---|
| Not open | Opens at 10:00:00 | None | Save passengers |
| Queued | About N ahead of you | None | Wait |
| Admitted | Your turn, 4:59 left | None | Book |
| Fully booked | No berths for this journey | None | See waitlist terms |
| Held | Berths B1-12, B1-13 are yours until 10:12 | None | Pay |
| Payment processing | Payment sent. We are confirming it. | Pending | None; safe to close |
| Payment failed | That attempt failed. Your berths are still held. | None taken | Try again |
| Hold expired | Your hold ended | None | Rejoin |
| Late payment | Your hold ended before payment arrived | ₹X being refunded | View refund |
| Booked | Ticket confirmed, PNR DEMO-7F21K9 | Paid | View ticket |
| Waitlisted | Waitlist 7. It may not be confirmed. | Paid | View terms, cancel |
| Promoted | Your waitlist ticket is confirmed | Paid, no longer refundable | View ticket |
| Not confirmed at charting | Not confirmed | ₹X being refunded | View refund |
| Refund delayed | Your refund needs our attention | ₹X still owed | View reference |
| Under review | We are checking your payment | Held for review | View reference |
| Service trouble | Booking is paused. Existing tickets are safe. | Unchanged | Retry |

Refreshing or opening another device returns to the same state. Each row gets a browser test that includes a refresh.

### 4.3 Consent

Before paying, the passenger ticks a box that starts unticked. It says a confirmed ticket has no refund and, for the waitlist, that promotion ends the refund right. The booking stores the terms version and time. The payment endpoint refuses a booking without it.

## 5. Booking state machine

```mermaid
stateDiagram-v2
    [*] --> HELD: berths found
    [*] --> WL_OFFERED: waitlist place reserved
    HELD --> BOOKED: captured
    HELD --> RELEASED: passenger lets go
    HELD --> EXPIRED: deadline
    WL_OFFERED --> WAITLISTED: captured
    WL_OFFERED --> RELEASED: passenger lets go
    WL_OFFERED --> EXPIRED: deadline
    WAITLISTED --> BOOKED: promoted
    WAITLISTED --> CANCELLED: passenger cancels
    WAITLISTED --> CHART_CANCELLED: charting
    BOOKED --> CANCELLED: passenger cancels
```

Every state and event pair has a defined result. Pairs marked "none" change nothing and report the current state.

| Event | HELD | WL_OFFERED | WAITLISTED | BOOKED | Ended states |
|---|---|---|---|---|---|
| Capture | BOOKED, issue PNR | WAITLISTED, then run promotion | Second capture: refund it | Second capture: refund it | Refund |
| Payment attempt fails | Stay; may retry | Stay; may retry | None | None | None |
| Amount or currency mismatch | Stay; payment to review | Stay; payment to review | Payment to review | Payment to review | Payment to review |
| Deadline passes | EXPIRED, promote others | EXPIRED, free the place | None | None | None |
| Passenger cancels | RELEASED, promote others | RELEASED, free the place | CANCELLED, part refund | CANCELLED, no refund, promote others | None |
| Berths freed | None | None | BOOKED if the whole party fits | None | None |
| Charting | EXPIRED | EXPIRED | Final promotion, else CHART_CANCELLED and refund | None | None |

A repeat of an event already applied, identified by its provider payment ID, does nothing. Ended states never reopen.

## 6. Inventory engine

### 6.1 Legs

A **run** is one train, origin date and class. A journey from station *a* to *b* uses legs `[a, b)`, so one passenger can leave a berth where the next one boards.

```
Berth 12   Mumbai ──── Surat ──── Vadodara ──── Kota ──── Delhi
leg              0           1             2         3
Asha       ██████████████████████                            [0,2)
Ravi                             ████████████████████████    [2,4)   allowed
Meera                  ██████████████████████                [1,3)   refused
```

### 6.2 One writer at a time per run

Every transaction that changes a run starts by locking its `runs` row. Bookings on different runs do not wait for each other. This one rule covers most of the hard cases:

- Holds, captures, cancellations, expiry, promotion and charting on a run cannot interleave.
- Freed berths are offered to the waitlist **in the same transaction** that frees them, so no new buyer can get in first.
- A closed run cannot gain a booking.
- Each transaction raises `runs.revision` by one, which gives live updates a true, gap-free order (§12).

**Lock order for every transaction:** run, booking, payment, refund. No network call happens while a lock is held.

**Evidence so far:** local PostgreSQL 18 probes on 2026-12-24, 32 clients, 10 to 12 seconds, one laptop. These are design checks, not benchmarks.

| Design | Result |
|---|---|
| Constraint only, no run lock | About 18 operations/s, with roughly 64 deadlocks |
| Run lock with berth choice, booking, revision and event row | About 980 operations/s, no deadlocks, no overlaps |
| Same, almost every request refused | About 1,050 operations/s |

Successful bookings per run number in the hundreds, so one writer is enough. The built engine meets the hold target at the rated admission rate (`docs/BENCHMARKS.md`).

### 6.3 The database refuses, whatever the code does

| Rule | Enforced by |
|---|---|
| No overlap on a berth | `EXCLUDE USING gist (berth_id WITH =, legs WITH &&) WHERE (active)` |
| An allocation belongs to the right run, booking, passenger and journey | Composite foreign keys that include `run_id` and `legs` |
| One berth per passenger | Unique passenger where active |
| `HELD` and `BOOKED` have exactly one active berth per passenger; every other state has none | Deferred constraint trigger, checked at commit |
| Journeys fit the route | Range checks: non-empty, bounded, within the route |

The fourth rule matters as much as the first. Without it, a bug could deactivate a ticket's berth and sell it again while the overlap constraint stays satisfied.

### 6.4 Keeping the lock short

- **Batches.** Each hold sends three batches: lock and clock, reads, writes. Berths are chosen in Go in between.
- **Warm connections.** A new connection spends several milliseconds planning its first queries. If it does that while holding the lock, everyone waits. Servers must run the engine's queries on every connection before they report ready.
- **No cache in front.** The plan allowed a read-only copy in Redis to refuse hopeless requests quickly. Phase 11 measured the engine without it and the target was met with room to spare, so it was not built (D-064).

The waiting room is what keeps the load at the rated level. The full crowd sent straight at one run overloads it: nothing is oversold, but answers take seconds.

### 6.5 Choosing berths

1. Consider berths free on every requested leg.
2. Use the fewest coaches, then the fewest bays, then bays that are close together.
3. Give lower berths to the passengers who need them: men from 60, everyone else from 45, and anyone who says so. We never ask why.
4. Give passengers the kind of berth they wished for: lower, upper or side.
5. Prefer the smallest unused gap around the journey, then leave spare lower berths, then take the lowest number.

Each rule decides only between choices that are equal on the rules before it. The search is exact: `chooseBerths` finds the best choice, and a test compares it with every possible one on 3,000 small trains. The same train and request always give the same berths.

**Every passenger gets a reason,** stored as a code with the booking: for example `lower_by_age`, or `wish_apart` when such a berth was free only away from the party. A test holds each reason against the berths. A party that is split over bays sees that before paying.

**Picking berths.** While nobody waits, a passenger may pick berths on the coach plan. They go through the same lock and constraint. If one is gone, nothing is held and the answer offers the nearest free set. While people wait, the engine chooses, because picking would only be a race for the same berths.

Berths do not change after booking, so a long journey can be refused although each leg has space on some berth. We count these as `refused_by_fragmentation` and report them.

### 6.6 Many trains

- **The timetable is a file:** 100 fictional trains over real cities, in `internal/booking/timetable.txt`. A test checks it.
- **Runs come by themselves.** Each server adds the runs of the next dates under one advisory lock, in two classes with two coaches each. The schema allows one run for a train, date and class. Berths are added half an hour before a run opens, and a run without berths cannot open.
- **Openings:** 3A at 10:00 and Sleeper at 11:00, three days ahead. Every 15 minutes one run opens at a time of its own, so there is always an opening to watch.
- **Limits hold across trains.** Two bookings on two trains hold two locks, so they cannot see each other. A hold therefore locks its run, then its account, then its address, always in that order, and counts afterwards. An account may have 4 live bookings, and an address 6 on one train and 24 in all.
- **Search reads summaries,** kept in memory for each run and rebuilt only when the revision of the run has changed.

## 7. Waiting room

- Joining returns a signed ticket. Nothing is kept per waiting person: Redis holds a few counts per run, a count per address, and a turn for those who took theirs.
- Everyone who joins before opening gets a random place, so arriving early or by script gives no advantage. The place follows from the ticket and a seed. The seed's fingerprint is public from the start and the seed from opening, so every page works out its own place and checks the draw. People who join after opening come behind, in order of arrival.
- There are three lanes, and each moves only when those before it are empty. People who signed in start in the front lane and guests in the middle one. Tickets beyond the first 4 of an address go one lane further back. Guests and accounts are counted apart. Nobody is refused. An IPv6 address counts by its /64.
- A page that waits reads only the public status, which is the same for everyone and may be cached for a second. It asks for itself once its place has come up.
- **All trains share one budget** of people per second (`ADMISSION_RATE`). Each train with people waiting gets an equal part, and a train nobody waits for gets none. This needs one Redis primary, not a cluster.
- The line never moves past the last ticket, so a quiet spell cannot save up admissions for a burst.
- When most people have left, few turns are taken. The line then doubles its speed every ten seconds, or the last ones would wait behind empty places. Turns given out stay below one and a half times the rate, after a short burst.
- Booking always requires a turn and a checked one-time code. The code is sent when the turn starts, by email to people who signed in and on the page to guests, and the account is saved when the code is right.
- Nobody can book in the first 10 seconds of a turn. A bot books in milliseconds and a person cannot, so without this the draw would be fair and the result would not.
- An unused turn ends after 5 minutes. Joining again means a new place at the back.
- Joining costs a small proof of work, fixed per account and run. An address may have 6 live bookings on a train, paid or not, and 6 expired holds within 30 minutes mean a wait. Postgres checks both, and the limits across trains (§6.6).
- If Redis is lost, the queue is lost. New bookings pause and people rejoin; tickets of the lost queue are not accepted. Existing bookings are not affected.

- **Guests wait behind people who signed in.** A new guest is free, so front places for guests would be front places for bots. The page says so before they join.

**People behind one shared address share these limits.** Mobile networks put many customers behind one IPv4 address, so they get fewer front places and may meet the limit of 6. Raising `FRONT_PLACES_PER_ADDRESS` helps them and helps bots.

Bot results describe our own simulated bots and are labelled that way.

## 8. Payments

### 8.1 One client, two providers

One Go client over `net/http` talks to either:
- **Razorpay Test Mode,** for people; or
- **`cmd/fakepay`,** a local server that copies the endpoints we use and can send late, duplicate, reordered, missing or mismatched events. It keeps its own ledger, which the tests use as an independent record.

**The provider is set per run** and copied to each order. Each has its own credentials, webhook path and secret, and an event from the wrong provider is rejected. Bots only ever use `fakepay`; we never load-test Razorpay. The UI always names the provider.

### 8.2 From order to ticket

1. **Create the order.** One order per booking. The booking ID is the order's receipt. If the reply to an order call is lost, the retry makes a new order; the first was never shown, so nobody can pay it. Razorpay documents that repeated receipts are refused, but Test Mode accepts them, so we handle both. If two requests race, the first saved order wins and both return it. The other is recorded as unused, still watched, and refunded if ever paid.
2. **Receive the webhook.** Verify HMAC-SHA256 over the raw body, save the event keyed by provider and event ID, and return 200. Razorpay allows [5 seconds, delivers at least once and does not guarantee order](https://razorpay.com/docs/webhooks/best-practices/).
3. **Settle.** A worker locks the run and applies §5. Settlement is keyed by the provider's **payment ID**, because the event ID header is not covered by the signature.
4. **Poll as a backup.** Unsettled orders are checked with `GET /orders/{id}/payments`, using the same settle function. This also makes local development work, because Razorpay cannot send webhooks to localhost.

Checkout's browser response is verified, then only triggers an immediate check. It never issues a ticket.

- **Capture is automatic,** and the sandbox checklist confirms the account is set that way.
- **Late authorisation:** Razorpay can [authorise a payment up to 3 days late](https://razorpay.com/docs/payments/payments/), so ended bookings are watched for 4 days.
- **Unknown orders and mismatches** go to review and raise an alert. They are never discarded.
- **Webhook secret rotation:** the current and previous secrets are both accepted during the change.

### 8.3 Refunds

```mermaid
stateDiagram-v2
    [*] --> REQUESTED
    REQUESTED --> PENDING: provider accepted
    REQUESTED --> PROCESSED
    PENDING --> PROCESSED
    REQUESTED --> FAILED
    PENDING --> FAILED
    FAILED --> REQUESTED: retried
```

- The refund row is created in the same transaction as the event that causes it. A worker then calls the provider.
- A timeout is retried with the same [`X-Refund-Idempotency`](https://razorpay.com/docs/api/refunds/create-instant/) key. A definite failure is retried with a new one. Before every call the payment's existing refunds are listed, and a matching one is taken as ours.
- There is at most one refund per payment, so the total can never exceed it.
- A review ends only when an operator accepts the payment or refunds it. Both are audited.

### 8.4 Proving no money is lost

Our own tables cannot show a payment we never heard about. So a scheduled job lists payments and refunds **from the provider** and compares them with ours. Two numbers have a target of zero:

- **Unaccounted:** captured at the provider, but not attached here to a ticket, a waitlist place, a cancelled ticket, a refund or an open review.
- **Overdue:** failed refunds, or reviews and pending refunds older than their limit. Creating a refund row does not clear this; the provider confirming it does.

## 9. Waitlist, cancellation and charting

**Joining**
- Offered only when the party does not fit. Making the offer reserves a place, so nobody pays for a full list.
- Before paying, the passenger sees roughly how many parties are ahead, the chart time, the deduction and that nobody can say how likely a berth is. We have no data for a number.
- The waitlist number is issued at capture. Capture also runs promotion, in case a berth was freed while they paid.

**Promotion**
- It is part of the function that every change to a run goes through, so no code path can forget it.
- A PNR is issued only when a booking has berths.
- Paid entries are checked in number order, and each one that fits **completely** is booked. A party of 4 that does not fit does not block someone behind it.
- **Rule we test:** after any transaction, no waitlisted booking could fit in the free berths.

**Cancellation**
- The passenger first gets a quote with status and refund. Cancelling sends those values back. If either has changed, for example because they were just promoted, nothing is cancelled and the new terms are shown.
- After charting nothing can be cancelled, because nobody could use the berth.

**Charting**
- Runs move `SCHEDULED → OPEN → CLOSED → CHARTED`. New holds stop 10 minutes before charting.
- A finished chart may add two revisions in that transaction, one before and one after the final promotion.
- Charting is one transaction: expire unpaid bookings, run promotion, cancel and refund the remaining waitlist, mark the run `CHARTED`. A crash rolls it back and it runs again.
- Money that arrives afterwards is refunded.

**Notifications** are written in the same transaction for promotion, late payment, chart cancellation and refund problems, so a passenger who closed the browser still finds out.

## 10. Data model

```mermaid
erDiagram
    TRAINS ||--|{ STATIONS : "stops at"
    TRAINS ||--o{ RUNS : "runs as"
    RUNS ||--|{ BERTHS : has
    RUNS ||--o{ BOOKINGS : receives
    RUNS ||--o{ RUN_EVENTS : emits
    BOOKINGS ||--|{ PASSENGERS : carries
    PASSENGERS ||--o{ ALLOCATIONS : gets
    BERTHS ||--o{ ALLOCATIONS : "sold as"
    BOOKINGS ||--o{ PAYMENT_ORDERS : "paid through"
    PAYMENT_ORDERS ||--o{ PAYMENTS : attempts
    PAYMENTS ||--o{ REFUNDS : "returned by"
```

| Table | Key columns and constraints |
|---|---|
| `users` | Random ID, display name, account type; for an account its address and when it was checked; for a guest a recovery code hash; when it was closed. Operators are not users. |
| `identities` | Provider and its ID for the person (primary key), user |
| `sessions` | User, kind of browser, last use, when it ended |
| `email_codes`, `operator_codes` | Keyed hash of a code, attempts, use; authenticator codes already used |
| `cities`, `trains`, `stations` | Name of each city; order, distance and times of the stops |
| `runs` | Train, date, class, provider, `opens_at`, `closes_at`, `chart_at`, `charted_at`, `revision`, waitlist limit. Its status follows from the times, so no job has to open or close a run. |
| `berths` | Run, coach, number, bay, type |
| `bookings` | User, run, `legs`, status, fare in paise, `pay_by`, `hold_expires_at`, `wl_number`, `pnr`, terms version and time, idempotency key and request hash, keyed hash of the client address. One per user per run while `HELD`, `WL_OFFERED`, `WAITLISTED` or `BOOKED`. |
| `passengers` | Name, age, gender, wish, whether they need a lower berth, and the reason for their berth |
| `allocations` | The constraints in §6.3 |
| `payment_orders` | Provider, order ID (unique), amount, one marked current per booking |
| `payments` | Provider payment ID (unique), amount, status |
| `payment_events` | Provider and event ID (primary key), processed time, raw body until it is applied |
| `refunds` | Payment (unique), amount, status, attempt, provider refund ID. Never more than the payment. |
| `run_events` | `(run_id, revision)` primary key, public changes |
| `notifications` | User, booking, kind; unique per cause |
| `operator_actions` | Append-only, without personal data |

Each phase adds the tables its code uses.

Fares are computed on the server and fixed at hold time. Times are stored in UTC and shown in IST with a fixed +05:30 offset. PNRs look like `DEMO-7F21K9`, so nobody mistakes them for real ones.

## 11. API

| Method and path | Purpose |
|---|---|
| `POST /auth/guest`, `POST /auth/recover` | Start as a guest; open a guest's bookings with a recovery code |
| `GET /auth/session` | Who the cookie belongs to, and the ways to sign in |
| `GET /auth/google`, `.../callback` | Sign in with Google |
| `POST /auth/email`, `.../verify` | Sign in with an emailed code |
| `GET` and `DELETE /api/account`, `GET /api/account/data` | Your account; delete it; download it |
| `DELETE /api/account/devices`, `.../{id}`, `POST /auth/sign-out` | Sign out everywhere, on one device, here |
| `POST /api/runs/{id}/otp`, `.../otp/verify` | One-time code of a turn: by email, or simulated on the page |
| `GET /api/stations`, `GET /api/search?from=&to=&date=` | Cities; trains between two of them on a day, with fares and what is left. Up to a second old |
| `GET /api/openings` | The next runs to go on sale |
| `GET /api/bookings/{id}/ticket` | Your booking with its train, passengers and history |
| `GET /api/runs/{id}` | One run, its stops and its other class |
| `GET /api/runs/{id}/status?from=&to=` | The queue and what is left for one journey, the same for everyone; cacheable for a second |
| `GET /api/runs/{id}/availability?from=&to=` | Free berths and fare; advisory |
| `POST` and `GET /api/runs/{id}/queue` | Join and get a ticket; take the turn with the ticket in `Queue-Ticket` |
| `POST /api/runs/{id}/bookings` | Hold berths, chosen by the engine or picked; needs `Idempotency-Key` |
| `POST /api/runs/{id}/waitlist` | Accept a waitlist offer; needs its own key |
| `GET /api/bookings`, `GET /api/bookings/{id}`, `GET /api/pnr/{pnr}` | Owner only |
| `POST /api/bookings/{id}/payment` | Record consent; create or return the order |
| `POST /api/bookings/{id}/payment/check` | Verify Checkout's response and check now |
| `POST /api/bookings/{id}/release` | Give up an unpaid hold |
| `GET /api/bookings/{id}/cancellation-quote`, `POST .../cancel` | Quote, then cancel with the quoted values |
| `GET /api/notifications` | Owner only |
| `POST /webhooks/{provider}` | Signature only |
| `GET /admin/money`, `POST /admin/money/{id}/resolve`, `POST /admin/money/compare` | Reviews, refunds and the comparison with the provider |
| `GET /api/runs/{id}/snapshot`, `GET /ws/runs/{id}?after=` | Grid and live changes |
| `POST /auth/operator`, `/admin/...` | Operators only |

**Idempotency:** the key is stored with the booking in one transaction, so a retry either waits for the first request or finds its result. Same key and body returns the same booking, even after admission has lapsed. Same key with a different body returns 422. Keys last as long as the booking.

**Errors** use RFC 9457 with stable codes: `not_open`, `not_admitted`, `otp_required`, `agent_window`, `no_berths`, `waitlist_full`, `booking_changed`, `consent_required`, `payment_window_closed`, `idempotency_key_reused`, `booking_paused`, `account_limit`, `berths_taken`, `picking_closed`. The full list is in `api/rail.yaml`.

Journeys use station **positions**, listed with each run.

## 12. Live events and UI

### 12.1 Live events

Each transaction on a run writes one `run_events` row with that run's new revision. Because the run is locked, revision order **is** commit order.

- A snapshot reads the grid and revision together, from one consistent database view.
- The browser applies each revision once. On a gap it asks for the missing rows from Postgres.
- A heartbeat carries the latest revision, so a lost final update is noticed too.
- Each server polls Postgres four times a second for every run someone watches, and shares the answer among its viewers. Redis is not involved.
- A viewer more than 500 revisions behind gets a new snapshot.
- Public events carry berth, legs and state, never a user, name or PNR.

### 12.2 Demo runs

A visitor should see everything at any hour, so there are two kinds of run:

- **Visitor run:** always open, with new inventory added as runs fill. People book here with Razorpay Test Mode.
- **Rush run:** opens every two to three minutes on a shortened timeline marked "demo clock". Bots book here with `fakepay`. Anyone can watch. Faults and resets touch only this run, and the schema refuses faults on a visitor run.
- Bots skip the queue but use the same booking and payment code as people. The page says so.
- Bots note each payment the provider accepted in a table of their own. "Payments lost" is counted from that table, so it includes payments we never heard of.

### 12.3 Rush screen

```
┌ Demo Express (fictional) · 3A · Demo clock ─────────── fakepay ┐
│ One berth, two passengers, never on the same stretch.          │
│ 9,412 attempts · 214 overlaps refused · 0 double-sold          │
│ 188 payments · 0 without a ticket, waitlist place or refund    │
├─────────────────────────────────────┬──────────────────────────┤
│ COACH B1                            │ LIVE                     │
│      BCT   ST   BRC  KOTA  NDLS     │ held      B1-12 BCT-BRC  │
│ 11   ████████████████████████       │ paid      B1-12          │
│ 12   ███████████▒▒▒▒▒▒▒▒▒▒▒▒▒       │ expired   B1-13          │
│ 13   ░░░░░░░░░░░░░░░░░░░░░░░░       │ promoted  WL 1 to B1-13  │
│ █ booked   ▒ held   ░ free          │                          │
├─────────────────────────────────────┴──────────────────────────┤
│ [Try to double-sell berth 12]   Operator: [Rush] [Lose webhooks]│
└────────────────────────────────────────────────────────────────┘
```

The numbers in this sketch are placeholders, and the built page is arranged a little differently (`DESIGN.md`).

- **Try to double-sell** is public. It attempts an overlapping insert in a transaction that always rolls back, on a rate-limited endpoint, and shows Postgres refusing it.
- **Operator faults:** lose, duplicate, delay or reorder webhooks, fail payments, and pause expiry. Killing real processes is for the local demo only.
- Each zero is shown with the volume behind it. An unavailable value says so and never shows as zero.
- The static site plays back a recorded real run, labelled with date and commit.
- The football, concert, merchandise and bag content is removed.

### 12.4 Quality bar

- WCAG 2.2 AA, with no serious axe findings.
- Works at 320px, where the grid keeps one line per berth, and by keyboard alone.
- Countdowns are announced at 5 min, 2 min and 30 s only. The live list is silent to screen readers and can be paused.
- State is never shown by colour alone.
- **Comprehension test:** after 30 seconds, 4 of 5 people new to the project can say what can never happen, and why two people can both have berth 12.

## 13. Failure matrix

| Failure | Required behaviour |
|---|---|
| Redis down or restarted | New bookings and queueing pause with 503. Payment, cancellation, expiry, tickets and webhooks continue. The API can start without Redis. |
| Postgres down | Bookings return 503. Webhooks return 5xx so the provider retries. |
| Reply lost after a hold | A retry returns the same booking |
| Crash after a webhook is saved | The worker resumes it |
| Webhook duplicated, reordered or missing | One effect, same final state |
| Two payment requests at once | One order is shown; any other is watched |
| Payment after the hold ended | Refunded; the berth is not taken back |
| Provider down | Hold stays until its deadline; retry offered |
| Refund call times out | Retried with the same key; one refund |
| Crash during promotion or charting | Rolled back and rerun |
| Browser disconnects | Missing revisions are replayed |
| Database restored from backup | Bookings stay closed until provider payments and refunds are compared and repaired |

## 14. Security and privacy

- **Guests** get a random server-made ID. The name is only a label, so typing someone's name opens nothing. A guest can make a recovery code, which works once.
- **Accounts** are opened with Google (OpenID Connect with state, nonce and PKCE) or a code by email: six digits, ten minutes, five tries, one use, stored as a keyed hash. The answer is the same whether or not an account exists.
- **Accounts join** by the provider's ID. An address joins two ways in only when nobody else can ever get it, which we accept for checked `@gmail.com` addresses alone.
- **Sessions** are signed `HttpOnly`, `Secure`, `SameSite=Lax` cookies with a row in `sessions`. Joining and waiting read only the signature; every other passenger route checks that the session has not ended. Changes from other sites are refused by their `Origin`.
- **Operators** sign in with a password and an authenticator code, each code once. Their cookie is separate and lasts eight hours.
- **Deleting an account** removes the name, address, devices and passenger names. Bookings and payments stay. It is refused while a ticket or hold is open.
- **Startup refuses** default secrets, `rzp_live_` keys, and `fakepay` on visitor runs unless `DEMO_PROVIDER=fakepay` asks for it.
- **Limits** cover guest creation, OTP attempts, recovery, bookings, unpaid holds and the double-sell button. Request limits count for all servers together, in [Seki](https://github.com/Siddhesh-source/seki), our own rate limiter, if `SEKI_ADDRESS` is set. While it or its Redis is away, each server counts by itself, and allows half as many guesses at codes and passwords. Without `SEKI_ADDRESS`, each replica allows its own share. The table is in `internal/railapi/limit.go`. Behind a proxy, the real client address must reach the API (phase 17).
- **Tokens** are never accepted in URLs. WebSockets check the origin and use a short-lived, single-use ticket.
- **Card and UPI details** go only to the provider's Checkout.
- **Personal data** stays out of logs, metrics, the audit log and public events. The body of a payment webhook is dropped once it is applied. Passenger details should go 30 days after the run; that job is not built yet.
- The site asks visitors not to enter real details.
- A content security policy allows only our origin and Razorpay. `/metrics` and operator routes are private. CI scans dependencies and secrets.

## 15. Operations

**Rated load (target):** 10,000 simulated clients arriving over 10 seconds for one run, admitted at 100 per second.

| Signal | Target |
|---|---|
| Double-sold berths, unaccounted payments, overdue money | 0 |
| Requests that end in a correct answer, over 30 days | 99.9%. Shed requests are reported beside it, not hidden. |
| Hold P99 for admitted users at rated load | under 500 ms |
| Webhook reply P99 | under 1 s |
| Provider capture to ticket, P99 | under 5 s |
| Hold deadline to berth back on sale, P99 | under 5 s |

- **Alerts:** any zero target broken, webhook failures, stuck events, failed refunds, items in review.
- **Logs and traces:** structured `log/slog` with request, run and booking IDs, traced from hold to ticket. Metric labels never contain users or IPs.
- **Migrations** are a separate, locked deploy step, not run by every replica at startup. Old tables are dropped only after nothing reads them.
- **Restore:** close bookings, restore, compare with the provider, repair, reopen. Rehearsed from a backup taken before both a capture and a refund. Data-loss and recovery-time limits are set once hosting is chosen.
- **Runbooks:** Redis loss, webhook disabled, failed refund, item in review, restore, secret rotation.
- **Versions:** Postgres 18 and Redis 7 everywhere. Today CI uses Postgres 18, while Compose, benchmarks and the proof containers use 16.

## 16. Proof and benchmarks

| Guarantee | Test |
|---|---|
| No double sale | Concurrent random bookings, payments, cancellations, expiries and charting, checked by a separate query over **tickets**, not over the `active` flag |
| The database refuses alone | Direct SQL for each rule in §6.3: overlap, missing berth, wrong run, wrong passenger, ticket without a berth |
| One legal order | Replay `run_events` by revision through a simple model; every step must be legal and the final state must match the tables |
| No lost money | Every payment fault against `fakepay`, then compare with its ledger |
| Any event order is safe | Every ordering of captured, failed, expired, cancelled and duplicate ends in a valid state |
| Fair promotion | The rule in §9, after every transaction |
| No surprise cancellation | Promotion racing cancel never applies terms the passenger did not see |
| Deadlines are exact | Capture just before and just after expiry, with the sweeper paused |
| The tests can fail | Each guard is removed in a test that isolates its layer, and that test must go red |
| The sandbox works | Manual Razorpay checklist: success, failure, retry, late payment, refund |

In CI, a missing service **fails** the suite instead of skipping it. Tests also check that work happened, so an engine that refuses everything cannot pass.

`make guards` takes away 89 guards one at a time, in Go, SQL, Lua and TypeScript, in a copy of the code. For each, a named test must fail with the expected message. CI runs it. Playwright drives the pages against a real server, with a reload in every state, and compares a picture of each state at three widths (`web/tests`). One guard is not on the list: the idempotency key on refunds. fakepay refuses to return more than was paid, so no test can show the key working alone.

**Benchmarks.** Old numbers describe the old engine and stay in a separate section. The old comparison between Postgres and Redis was also not like for like: the Postgres version only updated a counter, while the Redis version created full reservations.

1. **Phase 11, done:** the engine alone at the rated admission rate, at three times that rate, and with the full crowd. Local results are in `docs/BENCHMARKS.md`.
2. **Phase 16, done:** the rush at rated load. Every target in §15 that a load test can check was met in three of three hosted runs.
3. **Phase 16, done:** the same crowd with the queue and without it. Without it, three targets are missed. Load shedding was removed with the old engine, where it gave a **higher** admitted P99 (117 ms against 83 ms). The queue now keeps the load down.
4. **Phase 16, done:** three ways to choose berths. Seat-legs sold are nearly equal; groups sit together more often, and people who need a lower berth get one.

## 17. Existing defects

Found by reading the code and checked by a second reviewer. None has been reproduced by a test yet. That code has been removed, so the paths below exist only in Git history. "Tested in" is the phase that proves the rail engine does not repeat the problem. R12 is fixed: migrations take a Postgres advisory lock.

| # | Defect | Where | Tested in |
|---|---|---|---|
| R1 | Any typed name signs in as that user; "admin" becomes an administrator | `internal/auth/auth.go` | 12 |
| R2 | The waiting room can be skipped by never joining it, and token errors are ignored | `internal/waitlist/service.go`, `handlers/reservations.go` | 12 |
| R3 | Payment runs in a goroutine the event relay never waits for. A crash leaves the reservation confirmed and its stock unreturned. | `internal/payment/simulator.go`, `internal/outbox/relay.go` | 13 |
| R4 | A simulated out-of-order event applies the opposite result first, and it sticks | `internal/payment/simulator.go` | 13 |
| R5 | A failed payment returns stock in Postgres but not in Redis until reconciliation | `internal/store/store.go` | 13 |
| R6 | Public events include other users' IDs | `internal/store/store.go` | 12 |
| R7 | WebSockets accept any origin, and tokens work in URLs on every route | `internal/websocket/handler.go`, `internal/auth/auth.go` | 12 |
| R8 | A retry can get "not found", permanently after an undone hold | `internal/reservation/service.go`, `scripts/reserve.lua` | 12 |
| R9 | `/metrics` is public and its labels include user names and IPs | `internal/api/ratelimit_middleware.go` | 12 |
| R10 | A Redis error makes every rate-limited route fail, and the API cannot start without Redis | `internal/api/ratelimit_middleware.go`, `cmd/server/main.go` | 12 |
| R11 | A hold's Redis record expires with the hold, so the sweeper can miss it | `scripts/reserve.lua`, `scripts/expire.lua` | 11 |
| R12 | Every replica runs migrations at startup without an explicit lock | `cmd/server/main.go` | 17 |

## 18. Phases

Every phase ends with green tests, updated docs and something to show in under two minutes.

| # | Phase | You can show |
|---|---|---|
| 11 | Engine core: schema, constraints, run lock, allocation | A command-line rush that sells a train with no overlaps |
| 12 | Identity, waiting room, booking API, read-only grid | Holding and releasing berths in a browser |
| 13 | Payments and the passenger path | **First full demo:** book, pay, ticket, late-payment refund |
| 14 | Waitlist, cancellation, charting, notifications; old engine removed | A cancelled berth going to the next person waiting |
| 15 | Live events, rush screen, operator controls, storefront polish | The rush, with faults, in real time |
| 16 | Full proof suite and benchmarks | Evidence for every claim |
| 17 | **Done.** A crowd of a million: draw, public status, bot limits (§21) | One million simulated visitors, with the same proofs |
| 18 | Security review, operations, deployment, README | A public link |
| 19 to 29 | The product: see [`PRODUCT.md`](PRODUCT.md) §12 and §16 | |

The new engine was built beside the old one, which was removed in phase 14.

**If time runs short, cut in this order:** second class, agent window, recorded replay, extra fault controls, then **waitlist and charting together**. Without them, sold out is final and nobody pays to wait.
**Never cut:** §6.3, the saved webhook events, late-payment refunds, the provider comparison, or their tests.

## 19. Review record

Three independent reviews on 2026-12-24: product and design (Claude), engineering and payments (Claude), and a full review by Codex. They raised 47 findings, with overlap. The main changes:

| Finding | Change |
|---|---|
| Redis berth map had races in undo, free, reload and repair | Redis no longer takes part in booking (§6) |
| The constraint alone deadlocks, and ordered inserts do not fix it (confirmed by probe) | Run lock (§6.2) |
| A ticket could lose its berth without breaking the constraint | Commit-time check (§6.3) |
| New buyers could pass the waitlist | Free and promote in one transaction |
| Charting could refund people while berths were still held | One charting transaction |
| Event numbers could disagree with commit order | Revision from the run lock (§12.1) |
| "No lost payments" only checked our own tables | Comparison with the provider (§8.4) |
| "Paid in time" had two meanings | One rule and two deadlines (§4.1) |
| Cancelling during promotion could cost the whole fare | Quote, then cancel (§9) |
| Passengers could pay for a full waitlist | The offer reserves a place |
| Any visitor could open another's bookings by name | Random guest IDs (§14) |
| No demo until phase 16, and the old site broke at phase 12 | Phases reordered (§18) |
| Demo only worked at 10:00 IST | Visitor and rush runs (§12.2) |

**Considered and not taken:**
- *Email through a mail catcher:* in-app notifications cover the sandbox.
- *Porcupine for the new engine:* the run lock gives an explicit order, so replaying it is a stronger and simpler check.
- *Locking individual berths:* the run lock already covers it.

## 20. Open decisions

| Decision | Needed by | Default |
|---|---|---|
| Razorpay test keys and webhook secret, in `.env` only | End of phase 13 | Razorpay Test Mode for people, `fakepay` for tests and bots (D-103) |
| Hosting for the API, Postgres and Redis | AWS chosen 2026-12-25; layout proposed in `docs/AWS.md` | Local demo plus recorded replay |
| Official confirmation of rows marked "confirm" | Phase 15 | "Demo rule" label |
| Product name | Phase 15 | Renamed to `tatkal-booking-engine` (D-102) |

## 21. A crowd of a million

**The problem.** In the rated load, about nine requests in ten were people asking for their place in the queue. A million people asking every 2.5 seconds would be 400,000 requests a second. At 100 turns a second they would also wait 2.8 hours for a train that is full within seconds.

```mermaid
flowchart LR
  V[Visitors] -->|status, once a second per cache| C[CDN]
  C --> S[Public status]
  V -->|join, once| A[API]
  A -->|signed ticket| V
  V -->|only when it is their turn| A
  A --> P[(Postgres: one lock per run)]
```

1. **Nothing is stored for people who wait.** Joining returns a signed ticket. The account is saved when a turn is used.
2. **A draw that anyone can check.** The seed's fingerprint is published before joining starts, and the seed at opening. A place is worked out from the seed and the ticket.
3. **One public status for everyone:** how far the line has moved, what is still free for each journey, and whether the waitlist is full. Browsers work out the rest.
4. **People leave early.** When a journey is sold out and the waitlist is full, the page says so without a turn.
5. **Bots need addresses.** Each address gets 4 places in a lane; more go one lane back, and nobody is refused. Paid bookings count towards the limit per address too.
6. **Postgres still decides who gets a berth.** Nothing in §6 changes.

| Target, at 1,000,000 simulated visitors, a tenth of them bots | |
|---|---|
| Berths sold twice, payments without a place | 0 |
| Hold P99 | under 500 ms |
| Requests to our server caused by waiting | the same at 10,000 and at 1,000,000 |
| Holds won by bots on 20 addresses | 2% or less |

**What this does not claim.** The visitors are simulated and arrive over some minutes, and the load tool stands in for the CDN. It is not a million open connections. **The limits do not stop bots; they make them buy addresses.** Bots with one address each still get about twice their share (`docs/BENCHMARKS.md`).

Three things came out of building it:

1. **The line has to hurry.** People leave when the status says full, but their places stay. At 100 a second the last of a million would wait 2.8 hours behind empty places. So the line speeds up when few turns are taken.
2. **A fair draw is not a fair sale.** Bots book in milliseconds. With an address each, a tenth of the crowd took almost half the berths, until nobody could book in the first 10 seconds of a turn.
3. **A slow Redis gave answers to the wrong people.** That was a known defect in our client library (CVE-2025-29923). CI now scans for known vulnerabilities.
