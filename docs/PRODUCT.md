# From one train to a booking service: scope

Status: **proposed on 2026-12-25, revised the same day after a critical review (§15) and a hiring review (§16), approved by the owner the same day.** Nothing here is built yet. This is the source of truth for phases 18 to 29; [`RAIL.md`](RAIL.md) stays the source of truth for the engine. The build briefs are in [`prompt.md`](../prompt.md).

**Goal:** a visitor signs in, searches a route, compares trains, books, pays and gets a ticket worth keeping. The promise does not change: **no berth is sold twice on the same stretch, and no captured payment is lost.** It now has to hold across 100 trains at once.

## 1. What was asked, and where it is

| # | Request | Section | Phase |
|---|---|---|---|
| 1 | Real authentication; journey page after sign-in; dashboard of trains on the route; 100 seeded trains | §3, §4, §5 | 20, 23, 24 |
| 2 | Distributed rate limiter in Go | §7 | 22 |
| 3 | A highly polished PDF ticket | §8 | 25 |
| 4 | A polished, impressive workflow | §5, §9 | 19, 24 |
| 5 | Load test showing every train works under load | §10 | 26 |
| 6 | More features that strengthen the project | §11 | 28 |
| 7 | A premium landing page that tells the story | §9 | 27 |
| 8 | Better berth allocation, and an interface that shows it | §6, §9 | 19, 21, 24 |

## 2. What breaks when one train becomes 100

These follow from how the code works today. They matter more than the new screens.

| Today | With 100 trains | Change |
|---|---|---|
| `demoRoute` is one route written in Go | No second train can exist | Trains and stops come from a seed file (§4) |
| Each run lets in up to 100 people a second | 100 runs opening together let in **10,000 a second** | One **admission budget for the whole system**, shared fairly among runs (§7) |
| At most 6 live bookings per address **and run** | A bot books 100 trains and never meets a limit | Caps per account and per address **across runs** (§7) |
| The lock on a run also protects those limits | Bookings on two trains hold two different locks, so both can pass one limit | Lock the account, then the address, after the run, and count after that |
| Request limits live in each server's memory | Two servers allow twice as much | The distributed limiter (§7) |
| The session token is in `localStorage` | [OWASP advises against it](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html): any injected script could read it | An `HttpOnly` cookie (§3) |
| An address changes for free, so a bot can have many accounts | Same | A verified email makes each account cost something (§3) |

**What gets easier:** bookings lock one run, so different trains do not wait for each other. The load test must show this rather than assume it.

## 3. Accounts

> **Built** (phase 23). [`RAIL.md` §14](RAIL.md#14-security-and-privacy) describes it, and D-112 to D-119 say what changed on the way: guests now start one of three lanes back.

| Way in | For whom |
|---|---|
| **Google** (OpenID Connect, authorization code with PKCE) | Most people |
| **Email code:** six digits, ten minutes, five tries | People without Google |
| **Try as a guest** | Recruiters and anyone in a hurry. They keep everything if they sign in later |
| Passkey | Later. OWASP calls it [resistant to phishing](https://cheatsheetseries.owasp.org/cheatsheets/Passkey_Security_Cheat_Sheet.html) |

**Keep the guest.** A sign-in wall is where a busy visitor leaves.

**But a free guest account is also a free bot account.** So in a queue, guests wait in the back lane, which moves when the front lane is empty. On a quiet train they notice nothing. In a rush, a verified account goes first.

```mermaid
sequenceDiagram
    participant B as Browser
    participant A as API
    participant G as Google
    B->>A: Sign in
    A-->>B: Redirect with state, nonce, PKCE challenge
    B->>G: Sign in there
    G-->>B: Redirect with a code
    B->>A: Callback with code and state
    A->>G: Exchange code and PKCE verifier
    G-->>A: ID token
    A->>A: Check signature, audience, expiry and nonce
    A-->>B: Session cookie, back to the page they came from
```

- **Library:** [`coreos/go-oidc`](https://github.com/coreos/go-oidc). Its `Verify` does **not** check the nonce, so we do, and a guard test proves it.
- **Session:** a signed `HttpOnly`, `Secure`, `SameSite=Lax` cookie, plus a check of `Origin` on every change. A `sessions` table lets people see their devices and sign them out.
- **A crowd still costs nothing.** Joining and waiting read only the signature. Revoked sessions are checked when a turn starts, at booking, and on account pages.
- **Accounts join by provider ID, never by an unverified email.** Otherwise someone could take over an account by claiming its address.
- **Operators** stay separate and must use a second factor.
- The one-time code in a turn is now sent by email to signed-in people. Guests still see it on the page, marked as simulated.

**Out:** Aadhaar or any government ID, passwords, SMS.

## 4. Trains, routes and dates

> **Built** (phase 20). [`RAIL.md` §6.6](RAIL.md#66-many-trains) describes it.

- **100 fictional trains** over about 60 real cities on about 12 corridors, both directions. Names and numbers are invented. No IRCTC or Indian Railways names, data or logo.
- **One file in the repository** lists corridors, stops, distances and times. A test checks it: 100 trains, times that only go forward, no city twice on a train, 62 legs at most, and at least three trains between each pair of the ten biggest cities that share a corridor.
- **Dates:** each train runs daily, with the next three days on sale, in 3A and Sleeper, two coaches each. That is 200 runs and 28,800 berths for each date.
- **Arrival times** are stored with a day offset, because long trains arrive two days later.

**When does booking open?** Real Tatkal opens at 10:00 and 11:00. A visitor at midnight must still see everything:

| Run | Opens |
|---|---|
| Tomorrow and the day after | Already open |
| **Featured opening** | One train every 15 minutes, with a countdown and a real queue |
| Third day | At 10:00 (3A) or 11:00 (Sleeper), as in real life |

**Search** is one public, cacheable answer per route and date: every train that stops at both cities in the right order, with times, fare and berths left. It reads one saved summary per run, so a crowd searching does not touch the booking tables.

- **A summary is rebuilt only when its run has changed,** at most once a second. Three dates are 600 runs. Rebuilding all of them every second would be 600 needless queries a second on a small server.
- **A waiting page asks only for its own journey.** Today the public status lists every pair of stations: about 0.5 kB for 7 stops, but about 11 kB for 30. A crowd reads it every few seconds, so that would be some 20 times the traffic.

## 5. The workflow

```mermaid
flowchart LR
  L[Landing] --> S[Search<br/>from, to, date]
  S --> R[Trains on your route]
  R --> P[Who is travelling]
  P --> I{Signed in?}
  I -->|no| A[Sign in or guest]
  I -->|yes| Q[Queue, if one is open]
  A --> Q
  Q --> H[Berths held, 8 minutes]
  H --> Y[Pay]
  Y --> T[Ticket and PDF]
  T --> M[My trips]
```

**People can search before signing in.** You asked for the journey page after login; signed-in people do land there. But letting everyone look first shows the product at once, and asks for an account only when it is needed. See decision 1.

| Page | What makes it good |
|---|---|
| **Search** `/search` | Cities by name or code, swap button, date strip, recent routes. The link holds the search, so it can be shared |
| **Trains** `/trains` | One row per train: departure, arrival, duration, stops, fare and berths left per class. Sort by departure, duration or price; filter by class and time. When a train is full: waitlist length, and other dates with berths |
| **Train** `/trains/{run}` | Stops as a line with your stretch marked, and the live chart |
| **Booking** `/book/{run}` | One step at a time. Passenger details are kept if you go back, reload or sign in |
| **Ticket** `/tickets/{pnr}` | The ticket, PDF, calendar file, cancellation, and a **timeline of your money**: paid at, settled at, refunded at |
| **My trips** `/trips` | Coming up, past, refunds under way, saved passengers |

> **Built** (phase 24), except the PDF and the calendar file, which are phase 25. "Settled at" is not shown: we do not record it.

Berths left are advice, not a promise, and the page says when it last looked. Only a hold is a promise.

**Rules for every page:** each state has its own address and survives a reload. Loading, empty, error and paused states are designed, not left over. It works at 320 px, by keyboard and with a screen reader (WCAG 2.2 AA).

**How it is built:** React and TypeScript, built with Vite into files that the Go binary serves. One deployment, no second server. The API types are generated from [`api/rail.yaml`](../api/rail.yaml), so a change that breaks the page fails the build. The landing page is plain HTML and stays readable without JavaScript. See §16 for why.

## 6. Choosing berths

> **Built** (phase 21). The rules are in [`RAIL.md` §6.5](RAIL.md#65-choosing-berths) and the measurements, misses included, in [`BENCHMARKS.md`](BENCHMARKS.md#choosing-berths). The text below is the plan as it was approved.

This is the heart of a booking engine, and today it is the plainest part. `chooseBerths` looks for the tightest gap, then for company in the same bay. Three things are missing:

- **It never looks at age.** A passenger of 70 can get an upper berth while a lower one is free.
- **It never looks at the kind of berth.** Lower, middle, upper and side are stored and shown, but not used.
- **It splits groups that could sit together,** because a tight gap counts for more than one bay.

### New order

1. **Free on the whole stretch.** Never bent.
2. **Everyone in one bay,** if any bay can hold the party. Otherwise the fewest bays, next to each other.
3. **Lower berths for those who need them,** and to that person, not just to the party.
4. **What the passengers asked for:** lower, upper, side, or no wish.
5. **The tightest gap,** to keep long stretches free.
6. **Leave spare lower berths** for the next person who needs one.

**Who needs a lower berth:** men from 60 and women from 45, the ages the [Railways' own system uses](https://www.pib.gov.in/PressReleasePage.aspx?PRID=1486017), and people of any other gender from 45. Also anyone who ticks "I need a lower berth". We do not ask why, because the reason may be medical.

### A first trial

A throwaway prototype of rules 1, 2, 3, 5 and 6, on 2,000 simulated trains with 150 parties each, where 15% of passengers need a lower berth. The final code was measured again:

| | Today | Prototype |
|---|---:|---:|
| Groups in one bay | 83.9% | **88.8%** |
| Lower berth for those who need it | 78.1% at best | **98.3%** |
| Seat-legs sold | 89.87% | 89.68% |
| Long journeys served | 38.85% | 38.18% |

**It is not free:** kinder berths cost about 0.2 points of what is sold, and 0.7 points of long journeys. I think that is right for a railway. The page and the README should say it openly.

### Asking, and choosing

| Situation | What the passenger can do |
|---|---|
| **A queue is open** | State wishes. The engine picks in one step. Choosing from a map would waste a turn: the berth is often gone before the click lands |
| **No queue** | The same, or **tap berths on the coach plan** |
| A tapped berth was just taken | Nothing is held. The page shows what changed and offers the nearest set |
| Party does not fit one bay | Say so **before** payment: "3 in bay 4, 1 in bay 5" |

**Always say why.** The held page and the ticket carry the reason: *"Together in bay 3. Asha has a lower berth because she asked for one."* The engine returns reasons as codes, so a test can check that each is true.

The waitlist uses the same function, so promoted parties get the same care.

### Proof

1. **Never worse than it claims:** for random coaches, compare with a slow search of every combination, on rules 1 to 3.
2. **Same coach, same request, same answer.** Ties break by berth number.
3. **Each reason shown is true** for the berths given.
4. **Tapped berths go through the same constraint.** 200 people tap one berth; one gets it.
5. **Time:** at most 1 ms at P99 for four coaches, because the run is locked meanwhile.

**Targets,** on the trial's demand: at least 88% of groups in one bay, at least 97% of needed lower berths, at most 0.5 points fewer seat-legs sold.

**To try, with no promise:** placing people who travel alone in bays that are already broken up, so whole bays last longer.

## 7. Distributed rate limiter

One Go package, `internal/ratelimit`, with its state in Redis. A Lua script checks and counts in one step, so two servers cannot both take the last token.

- **Algorithm:** GCRA, a token bucket that needs one number per caller. It uses Redis's clock, so servers with different clocks agree.
- **Several limits in one round trip.** All pass or none is counted. A refusal must not use up another limit.
- **Answers** carry `RateLimit` headers and `Retry-After`, and the page counts down instead of showing an error.

| Limit | Counted by | If Redis is down |
|---|---|---|
| Reading (search, status) | Address | Limit in each server, as today |
| Sign-in and codes | Address **and** account | In each server, and stricter |
| Queue joins | Address | Booking is paused anyway |
| Live bookings, **across all trains** | Account and address | **Postgres decides**, never Redis |
| Admission, whole system | One budget, shared by runs | Booking is paused anyway |

**Fair shares:** each open run with people waiting gets an equal part of the admission budget. What a quiet run leaves goes to the busy ones. One famous train cannot starve 99 others.

**Proof**

1. Three servers and one caller: together they never allow more than the limit.
2. Servers whose clocks differ by a minute give the same result.
3. Redis is stopped and started in the middle: reads go on, and no booking cap is passed.
4. Each guard is removed once, and a test must notice.
5. The added time per request is measured and published.

## 8. The PDF ticket

It should look like something from a good railway, and nobody should mistake it for a real one.

```
┌──────────────────────────────────────────────────────────┐
│ DEMO EXPRESS 4012                          PNR DEMO-7F21K9│
│ Mumbai Central                                  New Delhi │
│ BCT  16:35  Fri 26 Dec  ───────●──────  08:35  Sat  NDLS  │
│                                                           │
│ Passenger        Age   Coach  Berth                 [QR]  │
│ Asha R.          31    B1     12  Lower                   │
│                                                           │
│ Fare  Tatkal charge  Total   Payment reference   Terms    │
│ FICTIONAL TICKET. NOT VALID FOR TRAVEL.                   │
└──────────────────────────────────────────────────────────┘
```

- **Your stretch, drawn:** the berth as a line with your part filled. It is the idea of the whole project, on paper.
- **The QR code** holds a signed link to `/verify`. That page says valid, cancelled or unknown, and shows the train and berth but **no names**. A changed code fails.
- **Made on request from the saved booking,** never inside the payment step. A PDF problem cannot cost anyone a ticket.
- **Same booking, same file.** A cancelled ticket prints as cancelled.
- A4 and phone screens, real text rather than a picture, embedded fonts, black-and-white safe.
- Emailed after payment, with a calendar file.

**Library: decide by a short trial.** The Go choices are in motion: [`fpdf`](https://pkg.go.dev/codeberg.org/go-pdf/fpdf) moved to Codeberg and released in May 2026, and [`gopdf`](https://github.com/signintech/gopdf) is lower level. Try both on this ticket. **Test a name in Devanagari first:** joining its letters correctly is where simple PDF libraries usually fail. Drawing with a headless browser would solve that, but needs memory our small server lacks.

## 9. Look and feel

> **Changed 2026-12-25 (D-101).** The owner rejected a redesign and kept the printed-chart look. The coach plan, the journey line and a tighter layout were built on it. Shared fonts, a dark theme and motion below are not planned now.

### What is wrong today

I looked at the pages at 1440 px and 375 px.

| Seen | Why it hurts |
|---|---|
| 72 nearly empty rows fill most of the booking page | The largest thing on screen says nothing yet |
| Name and age come before any train or price | It asks before it gives |
| "Join the queue" when nobody is waiting | It sounds like a delay. It should say "Book" |
| Berths are a list: B1-1, B1-2, B1-3 | Nobody can see who sits by whom, which is what §6 improves |
| On the rush page the chart starts below the middle, under a gap | The best part is half hidden |
| Headline type is Bahnschrift, which comes with Windows | Macs and phones show a different font, so the design changes by device |

### The idea: one line, everywhere

A journey is a line between stations. A berth is a line with parts taken. A payment is a line of steps. **One drawing, used for all of them,** makes the product recognisable and carries the promise: two parts may touch, and never overlap.

| Where | The line shows |
|---|---|
| Search result | Departure, stops, arrival, with your stretch filled |
| Berth | Who has it, and from where to where |
| Queue | Your place moving towards the front |
| Ticket and PDF | Your stretch on your berth |
| Payment | Paid, settled, ticketed or refunded |
| Landing page | The puzzle the visitor plays with |

### The coach plan

The new main view of a train. The chart stays one tap away, because it shows time where the plan shows space.

```
 Coach B1            your stretch: Surat to Kota
 ┌─ bay 1 ────────┬─ bay 2 ────────┬─ bay 3 ────────┐
 │ UB 3 ▓   6 ░   │ UB 11 ░  14 ░  │ UB 19 ▓  22 ▓  │
 │ MB 2 ▓   5 ░   │ MB 10 ■  13 ░  │ MB 18 ▓  21 ░  │
 │ LB 1 ▓   4 ▓   │ LB  9 ■  12 ■  │ LB 17 ▓  20 ▓  │
 ├─ aisle ────────┼────────────────┼────────────────┤
 │ SL 7 ░   SU 8 ▓│ SL 15 ░  SU 16░│ SL 23 ▓  SU 24░│
 └────────────────┴────────────────┴────────────────┘
   ■ yours    ░ free on your stretch    ▓ taken
```

- **It answers one question: is this berth free for me?** Tap a berth to see its whole line, and who gets off where yours begins.
- One coach at a time; on a phone, one bay after another. Every berth is a real button with a full name, so it works by keyboard and screen reader.
- **When your berths are chosen, they fill in one after another,** and the reason appears beside them. This is the moment the page is built around.

### Rules

- **Type:** one display family for signs and numbers and one for text, both open licence and served by us, so every device looks the same. At most 100 kB together.
- **Colour:** keep ink, paper and green. Red stays for trouble only. A dark theme, since people watch the rush in the evening.
- **Motion:** three moments only: your place moves, your berths fill, your ticket arrives. Each under half a second, and none if the visitor has asked for less motion.
- **Space:** one main thing per screen and one main button. Details open on request.
- **Words:** say what happens. "Berths held until 10:08", not "Reservation pending".
- [`DESIGN.md`](../DESIGN.md) now says no motion and system fonts only. Phase 19 changes both, on purpose.

**Checked by:** screenshots of every state at 320, 768 and 1440 px in CI, an automatic accessibility check, and five people booking without help.

### The landing page

It tells one story, and each part is real rather than decoration:

1. **"72 berths. A million people. Ten o'clock."** One search box, one button.
2. **The puzzle:** one berth, two passengers. The visitor drags a third journey onto it and sees it refused.
3. **The rush:** the live or recorded run, filling the chart.
4. **Press "sell it twice"** and watch Postgres refuse.
5. **What goes wrong with money:** lost, late and doubled payments, and where each one ends.
6. **The numbers,** each linked to its test, with what was simulated beside it.
7. **How it works,** one diagram, for engineers. Then the code and the write-up.

**It must stay fast.** Targets: main content in 2.5 s on a mid-range phone, no layout jumps, readable without JavaScript.

## 10. Load test across every train

| Test | Crowd | It must show |
|---|---|---|
| **Everything opens at once** | 100,000, then 1,000,000 visitors over 100 trains | Nothing sold twice on any train; no payment lost |
| **One famous train** | 80% want 5 trains | The other 95 stay as fast as without the crowd |
| **Whole journey** | Search, compare, book, pay, PDF | Each step within its target |
| **Bots across trains** | 10% bots, many trains each | The caps across trains hold |
| **Two servers, one killed** | Mid-rush | Nothing lost; the other carries on |
| **Redis restarted** | Mid-rush | Booking pauses and returns; paid tickets are untouched |

| Target | Value |
|---|---|
| Berths sold twice; payments without a place | 0, checked for **each** train |
| Hold P99 | 500 ms |
| Hold P99 on a quiet train during a rush elsewhere | At most twice its value alone |
| Search P99, at the server | 200 ms |
| PDF P99 | 1 s |
| Trains that sold at least one ticket | 100 of 100, so a dead train cannot pass |

The report shows one small chart per train, all 100 on one page. That picture is the evidence.

**Said openly:** visitors are simulated, and Google and Razorpay are never load tested. Test visitors sign in through a separate door that a public server refuses to open. Laptop and AWS results stay apart.

## 11. More features

Ordered by how much each adds to the story for its size.

| Feature | Why | |
|---|---|---|
| **Swap for a better berth** | When a lower berth or a place in your bay comes free, offer it. One berth is exchanged for another in one step, so nobody is ever without | Build |
| **Change berth on the way** | The train looks full, but B1-12 is free to Kota and B2-31 after it. Offer both as one ticket. The engine sells by the leg, so it can find this. **The most original feature here** | Build |
| **Follow a payment** | One page per booking with every step from order to ticket, for operators | Build |
| **Operator console** | All trains, queues, money to review, faults to switch on | Build |
| **Dashboards, traces and alarms** | See one booking travel through the system | Build |
| **Other choices when full** | Next train, next day, nearby city | Build |
| Status page | Shows real health and past incidents | Build |
| Hindi | The page and the ticket | If time allows |
| Chance that a waitlist clears | Only from our own past runs, with the sample size shown | Later |
| Connecting trains | A search problem of its own, and it locks two runs at once | Later |
| Chat assistant, recommendations, loyalty points | Add nothing to the promise | No |

**"Change berth on the way" touches the core.** The database now insists on exactly one berth per passenger. It becomes "berths that cover the whole journey without gap or overlap", enforced at commit. It gets its own phase, its own proofs, and can be left out without harm.

## 12. Phases

Design comes first because it is cheap to change on paper. After that, correctness first, then the parts people see. The landing page comes late because it quotes measured numbers.

| # | Phase | Done when |
|---|---|---|
| 19 | **Design:** the trains page, the berth page and the ticket, as working pages on the current look, with four trains (D-101) | You approve them on a phone and a laptop |
| 20 | **100 trains:** seed file, dates, search by date, caps and admission across trains | The random booking test runs on many trains together and finds no overlap |
| 21 | **Berth choice:** bays, lower berths, preferences, reasons | The targets in §6 are met, or the misses are published |
| 22 | **Distributed limiter** | The five proofs in §7 pass |
| 23 | **Accounts:** Google, email code, guest upgrade, cookie sessions | The security review of sign-in has no serious finding |
| 24 | **Product pages:** search, trains, booking, ticket, trips | Every state passes a browser test with a reload, at 320 px and by keyboard |
| 25 | **PDF, verify page, email** | A changed QR fails, and a cancelled ticket says so |
| 26 | **Load across all trains** | Every target in §10 is marked met or not |
| 27 | **Landing page and README** | Four of five new people can say what it does after 30 seconds |
| 28 | **Extras** from §11, one at a time | Each has its own proof |
| 29 | **Operate it:** traces, targets with alarms, operator console, a failure day, deploying during a rush | From a PNR to the failing step in under two minutes; no booking fails because of a deployment |

**Phase numbers name the work, not the order. §16 gives the order,** and puts the release on AWS (phase 18, [`AWS.md`](AWS.md)) first. **If time runs short, cut in this order:** Hindi, the rest of 28, then email. **Never cut:** the caps across trains, or §10.

## 13. Risks

| Risk | Answer |
|---|---|
| It turns into many features and no story | Every page serves the promise, or it waits |
| The $120 AWS plan is one small server | Measure 100 trains on that size in phase 26, before release |
| **The disk fills.** Three dates of 100 trains stay small, but a new date arrives daily and nothing is deleted | Bookings and rushes are never deleted. Berths for a date are made only when it goes on sale, rushes run only while someone watches, and phase 20 measures the growth. Unsold past runs may need a rule later |
| Real email addresses are personal data | [`RAIL.md`](RAIL.md) §14 promises to erase passenger details after 30 days, and the code does not. **Settled:** names, addresses and contact fields are erased after 30 days, built in phase 18 |
| Google or email is down | The other way in and guests still work |
| Someone takes a ticket for real | Invented train names, and "not valid for travel" on every page of the PDF |

## 14. Decisions

The owner accepted all eight on 2026-12-25.

| # | Question | Decision |
|---|---|---|
| 1 | Sign in first, or search first? | **Search first,** sign in to book |
| 2 | Run sign-in ourselves with Google, or use a service such as Cognito or Auth0? | **Ourselves:** one library, no monthly service, and more to show |
| 3 | Go templates and plain JavaScript, or React? | **React with TypeScript.** Changed after the hiring review (§16). The engine stays plain Go |
| 4 | Keep personal details for good, or erase after 30 days? | **Erase names and emails, keep bookings.** You said delete nothing; that was before real email addresses |
| 5 | Is "change berth on the way" in? | **Yes, last** |
| 6 | Give up about 0.2 points of sales for better berths (§6)? | **Yes** |
| 7 | Let people tap their own berth? | **Yes, but not while a queue is open** |
| 8 | Release what exists now, before the new features? | **Yes** (§16) |

**Needed from you when phase 23 starts:** a Google Cloud OAuth client, and an email sender. Phase 18 needs the AWS account, the date it was opened, and a new Razorpay test key. Phase 19 needs your eye. Phases 20 to 22 need nothing.

## 15. The critical review

I went through the first version as five sceptical readers. What changed:

| Reader | Objection | Answer |
|---|---|---|
| **Passenger** | "You gave my mother an upper berth, and split us up" | §6 is new |
| **Passenger** | "I want to see where we sit" | Coach plan (§9) |
| **Designer** | "Good idea, buried under an empty table. And the font is only on Windows" | §9 is rewritten, and design is the first phase |
| **Attacker** | "Emails cost me something, so I will use guests" | Guests wait in the back lane (§3) |
| **Operations** | "Your search page runs 600 queries a second when nobody is there" | Rebuild only what changed (§4) |
| **Operations** | "Longer routes make your status 20 times bigger" | One journey per answer (§4) |
| **Hiring manager** | "Ten phases. What do I see in two minutes?" | See below |

**The two minutes.** Everything serves this path: open the page, search, see trains, tap "Book" as a guest, watch the berths fill and read why, pay with a test card, get the PDF, scan its code. Then press "sell it twice". **If a feature is not on this path and proves nothing, it is cut first.**

**Still weak, and not solved here**

- **It is a lot for one person.** The honest smaller version is phases 19, 20, 21, 24, 25 and 27 with guest accounts only. It leaves out the limiter, sign-in and the test across trains, and it is the plan to fall back to if time runs out.
- **The berth trial used random demand.** Real trips cluster at the ends of a route. Phase 21 repeats it with uneven demand, and the gain may shrink.
- **All visitors and bots are ours.** No number here says how real scalpers would act.
- **The hosted server is small.** The design may hold on a laptop and miss its targets there.

## 16. The hiring review

**Goal:** a strong signal for backend and full-stack roles. No project guarantees an offer. This one can earn the interview, and give its owner plenty to say there.

### Where it stands

| What a reviewer looks for | Today | Gap |
|---|---|---|
| Hard backend problem, solved with care | **Strong:** constraints, one lock per run, idempotent payments, fault tests | None. This is the reason to call |
| Proof | **Strong:** a million simulated visitors, and guards that must fail when removed | Hidden in long documents |
| Runs in production | **Missing** | No live site, container image or infrastructure code on `main` |
| Can be operated | Partial: metrics and logs | No traces, alerts, runbook or practised restore |
| Full stack | **Weak:** about 1,300 lines of plain JavaScript | No TypeScript, no component work, no browser tests |
| Product sense | Partial | One train, and a form before any choice |
| First two minutes | **Weak** | See below |

### The front door was the cheapest win

| Found on 2026-12-25 | Now |
|---|---|
| The GitHub description still described the removed engine | New text is drafted; the owner publishes it |
| No topics and no website link | Drafted with it |
| The README did not link the [recorded rush](https://siddhesh-source.github.io/tatkal-booking-engine/) | Linked at the top |
| No picture of the product | A clip of a rush, and the refused double sale |
| [`BLOG.md`](BLOG.md) planned five posts about the old engine | Five posts about this one |
| No release | [`CHANGELOG.md`](../CHANGELOG.md) is written; the tag waits for the owner |
| The name `flash_sale` describes the old project | Renamed to `tatkal-booking-engine` (D-102) |

### Why React after all

I first advised against it, because it adds a second build. That is right for the engine and wrong for the goal: full-stack roles commonly ask for React and TypeScript, and this repository shows neither. **It earns its place** where state is hard: a live coach plan, a queue, a payment that may arrive late.

What makes it more than a rewrite:

- **Types from the API description,** checked in CI on both sides.
- **The event rules as one small, tested module:** apply each revision once, ask for what was missed.
- **Browser tests of failure:** pay and close the tab; go offline in the queue; let the hold run out while paying.
- **Budgets in CI:** script size, page speed, accessibility.

### Order of work

Each step leaves something finished to show. You can stop after any of them.

| Step | Work | What it adds |
|---|---|---|
| **A. Front door** | Description, topics, link, README with a picture and a short clip, first tagged release | The work already done becomes visible |
| **B. Live** | Phase 18 with today's product: image, infrastructure as code, automatic deployment, HTTPS, backups and a practised restore | "It runs, here is the link" |
| **C. Full stack** | 19, 20, 21, 24, with guest accounts | Search, coach plan, booking in React and TypeScript |
| **D. Depth** | 22, 23, 26, 29 | Distributed limiter, real sign-in, 100 trains under load |
| **E. Finish** | 25, 27, then 28 if wanted | PDF, landing page, extras |

**B comes before C on purpose.** A live link to one train beats a plan for a hundred. **Watch the date:** the AWS free account ends after six months or when the credit is spent, so start it when applications start.

### Phase 29, the backend work that was missing

| Work | What it shows |
|---|---|
| **One trace per booking,** from request to webhook to ticket | Finding a problem across asynchronous steps |
| **Two targets with alarms:** bookings answered in time; payments settled in time | Knowing what to be woken up for |
| **A failure day:** kill a server, fill the disk, stop Redis, restore the database. Publish what broke | Running a system, not only writing it |
| **Deploy and migrate during a rush** without a failed booking | The hardest ordinary task in backend work |

**Still no** Kafka, Kubernetes or microservices. Nothing here needs them, and a good interviewer will ask why they are there. Saying why they are absent is the stronger answer.

### In the interview

The owner must be able to explain these without notes:

1. Why a lock per run **and** an exclusion constraint?
2. A payment arrives after the hold expired. What happens, step by step?
3. What fails when Redis stops, and what does not?
4. What does "a million visitors" **not** prove?
5. What would you change for 100 times the load?

### Lines for a résumé

Every number is from [`BENCHMARKS.md`](BENCHMARKS.md).

- Built a train booking engine in Go and PostgreSQL that sold no berth twice and lost no payment with 1,000,000 simulated visitors on one laptop (hold P99 47 ms).
- Designed a queue in which waiting visitors add about 20 requests a second to the server, whether 10,000 or 1,000,000 are waiting.
- After C: built the React and TypeScript client, with types generated from the API.
- After D: add only what was measured.

**Keep "simulated" and "one laptop".** Removing them gets one more click and loses the interview.
