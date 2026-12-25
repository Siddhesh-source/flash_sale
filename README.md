# Tatkal booking engine

[![CI](https://github.com/Siddhesh-source/tatkal-booking-engine/actions/workflows/ci.yml/badge.svg)](https://github.com/Siddhesh-source/tatkal-booking-engine/actions/workflows/ci.yml)

A Go and PostgreSQL booking engine for 100 fictional Tatkal trains, and a crowd that arrives in the same minute.

**Its promise:** no berth is sold twice on the same stretch of track, and every captured payment ends as a ticket, a waitlist place or a refund.

**[Watch a recorded rush](https://siddhesh-source.github.io/tatkal-booking-engine/)**, no installation needed.

![Bots fill a train within seconds of opening. Berths sold twice and payments lost both stay at zero.](docs/img/rush.gif)

*600 bots rush one train on a local server, shown at about twice the real speed. Each row is a berth; a gap in the bar is where one passenger leaves and the next one boards.*

| | |
|---|---|
| **0** berths sold twice, **0** captured payments lost | 1,000,000 simulated visitors, one laptop |
| **47 ms** to hold a berth, P99 | in the same run |
| **About 20 requests a second** caused by waiting | the same with 10,000 and with 1,000,000 visitors |
| **87 safety checks**, each removed once | a test failed every time |

The conditions are in [A crowd of a million](#a-crowd-of-a-million).

> **Status:** you can search 100 fictional trains by date, state wishes or pick berths on a live coach plan, pay in Razorpay Test Mode, wait on the waitlist, cancel, and watch bots rush a train. It runs locally; a public deployment comes next ([plan](docs/PRODUCT.md)).

## The problem

One berth can carry two passengers, if the first leaves before the second boards. So a seat map is not enough: every berth has to be checked leg by leg, while a crowd arrives in one second and payments confirm late, twice or never.

```
Berth 12   Mumbai ──── Surat ──── Vadodara ──── Kota ──── Delhi
Asha       ██████████████████████
Ravi                             ████████████████████████    allowed
Meera                  ██████████████████████                refused
```

**Try to break it.** The rush screen has a button that skips our own checks and writes the double sale straight to the database:

![After pressing "Try to sell a berth twice", the page shows the refusal from Postgres, which names the constraint.](docs/img/refused.png)

## How it works

- **Postgres decides who gets a berth.** Every change to a train locks one row first, so changes happen one at a time. An exclusion constraint refuses overlapping berths, and a check at commit refuses a ticket without a berth, even if the Go code is wrong.
- **One function settles money.** Webhooks, polling, the browser's reply and a comparison with the provider all end there. It decides once per payment, so the order of the news does not matter.
- **Berths are chosen for people.** A party sits together if any bay can hold it, and lower berths go to those who need them. Each passenger is told why they got their berth. The choice is exact and [measured](docs/BENCHMARKS.md#choosing-berths), including where it does worse.
- **Freed berths go to the waitlist first.** The transaction that frees a berth also gives it to the next party that fits. Nobody can get in between.
- **Nobody is cancelled on terms they did not see.** Cancelling sends back the quoted refund. If anything has changed, nothing is cancelled.
- **Every change is live and in order.** Each transaction on a train writes one numbered event. The browser applies each number once, and asks for what it missed.
- **Waiting costs the server nothing extra.** Places come from a draw that every browser can work out and check, so a waiting page only reads one public status that a cache can answer.
- **Redis only runs the queue.** If it fails, new bookings pause. Tickets, payments and refunds go on.

```mermaid
stateDiagram-v2
    [*] --> HELD: berths found
    [*] --> WL_OFFERED: train is full
    HELD --> BOOKED: paid
    HELD --> RELEASED: given up
    HELD --> EXPIRED: too late
    WL_OFFERED --> WAITLISTED: paid
    WL_OFFERED --> RELEASED: given up
    WL_OFFERED --> EXPIRED: too late
    WAITLISTED --> BOOKED: a berth came free
    WAITLISTED --> CANCELLED: passenger cancels
    WAITLISTED --> CHART_CANCELLED: chart prepared
    BOOKED --> CANCELLED: passenger cancels
```

The full design is in [`docs/RAIL.md`](docs/RAIL.md).

## A crowd of a million

A load test sent 1,000,000 simulated visitors at one train with 72 berths, a tenth of them bots, through the real HTTP API on one laptop.

| | 10,000 visitors | 1,000,000 visitors |
|---|---:|---:|
| Berths sold twice | 0 | 0 |
| Captured payments lost | 0 | 0 |
| Hold P99 | 23 ms | 47 ms |
| Server requests each second caused by waiting | about 20 | about 20 |

The visitors arrive over eight minutes, and the load tool stands in for the CDN and miniredis for Redis. Bots on 20 addresses won nothing; bots with an address each still win about twice their share. [`docs/BENCHMARKS.md`](docs/BENCHMARKS.md) has the method and the limits.

## Try it

You need Go (see `go.mod`) and Docker.

```bash
make infra-up            # Postgres and Redis
export DATABASE_URL='postgres://user:pass@localhost:5432/flashsale?sslmode=disable'
export SESSION_SECRET=$(openssl rand -hex 32)
export RAZORPAY_KEY_ID=rzp_test_... RAZORPAY_KEY_SECRET=...   # from your Razorpay dashboard, in Test Mode
make run                 # page and API on http://localhost:8080
```

Find a train, enter the one-time code, hold a berth and pay in Razorpay Test Mode. No real money moves, and the server refuses live keys. [`docs/PAYMENTS.md`](docs/PAYMENTS.md) has the setup.

Thousands of bots cannot pay through Razorpay, so they pay `fakepay`, a pretend provider that speaks the same protocol. Tests, load runs and the opening rush use it. Visitors do not.

```bash
export FAKEPAY_URL=http://127.0.0.1:8091
export FAKEPAY_KEY_SECRET=$(openssl rand -hex 16) FAKEPAY_WEBHOOK_SECRET=$(openssl rand -hex 16)
make run-fakepay &
make run
```

The pages are React and TypeScript in `web/`. `make web` builds them into the server and needs Node 22.18 or later. Without that step the API works, and a stand-in page says what to run.

Open <http://localhost:8080/rush> to watch 600 bots rush a train of their own every few minutes. Press "Try to sell a berth twice" to see Postgres refuse. Signed in as an operator, you can also lose payment messages, fail payments and stop holds from expiring.

Without Google and mail settings, everyone books as a guest. To try Google sign-in without Google, run `make run-fakeid` and set `GOOGLE_ISSUER=http://127.0.0.1:8092` with any client ID and secret.

The API is described in [`api/rail.yaml`](api/rail.yaml). Metrics are on `127.0.0.1:9091`, not on the public port.

## Configuration

| Variable | Purpose |
|---|---|
| `DATABASE_URL` | Postgres; required |
| `SESSION_SECRET` | Signs sessions; required |
| `REDIS_URL` [`redis://localhost:6379`] | The queue |
| `OPERATOR_PASSWORD`, `OPERATOR_TOTP_SECRET` | Operator sign-in with an authenticator app; off when unset, and never one without the other |
| `PUBLIC_URL` [`http://localhost:8080`] | Where people reach the site. A proxy must pass this host on unchanged |
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | Sign-in with Google. Allow `PUBLIC_URL` + `/auth/google/callback` as a redirect address in the Google console |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_USER`, `SMTP_PASSWORD`, `EMAIL_FROM` | Codes by email, over TLS only |
| `API_ADDR` [`:8080`], `METRICS_ADDR` [`127.0.0.1:9091`] | Where to listen |
| `DATABASE_CONNS` [`20`] | Warm database connections |
| `ADMISSION_RATE` [`100`] | People admitted from the queue each second, for all trains together |
| `FRONT_PLACES_PER_ADDRESS` [`4`] | Queue tickets of one address that go in front; more wait behind |
| `TURN_PAUSE_SECONDS` [`10`] | Start of a turn in which nobody can book, so that bots win nothing by being fast |
| `TRUSTED_PROXIES` | Networks of your own proxies or CDN, such as `10.0.0.0/8`. Only they may name the client in `X-Forwarded-For` |
| `PROOF_BITS` [`14`] | Work needed to join the queue |
| `RUSH_BOTS` [`600`] | Bots in each rush; 0 switches rushes off. Needs fakepay |
| `DEMO_PROVIDER` [`razorpay`], `RAZORPAY_*`, `FAKEPAY_*` | Payments, see [`docs/PAYMENTS.md`](docs/PAYMENTS.md) |

## Development

```bash
make test      # all tests with the race detector; needs TEST_DATABASE_URL and TEST_REDIS_URL
make verify    # build, vet, tests and lint
make web-check # types against api/rail.yaml, and the compiler
make web-test  # drives the pages in a browser
```

```
cmd/api          server and background jobs
cmd/fakepay      pretend payment provider with its own ledger
cmd/fakeid       pretend Google, for trying sign-in on one machine
cmd/rush         command-line rush against the engine
cmd/record       saves one rush for the static site
cmd/load         sends a crowd through a running server
cmd/guards       removes each guard and expects a red test
internal/booking     berths, waitlist, charting and money rules
internal/cashier     webhooks, polling, refunds, comparison with the provider
internal/railapi     HTTP API, live events and pages
internal/rush        the bots on the rush screen
internal/waitingroom the queue: counts in Redis, turns
internal/draw        signed tickets and the draw for places
internal/identity    guests, accounts, sessions and operators
web                  the pages, and their browser tests
migrations           schema, applied on startup
```

## Documentation

- [`docs/PRODUCT.md`](docs/PRODUCT.md): what comes next, and why
- [`docs/RAIL.md`](docs/RAIL.md): scope and design
- [`docs/PAYMENTS.md`](docs/PAYMENTS.md): payment setup and the sandbox checklist
- [`docs/BENCHMARKS.md`](docs/BENCHMARKS.md): measurements, with old and new engines kept apart
- [`docs/PROGRESS.md`](docs/PROGRESS.md) and [`docs/DECISIONS.md`](docs/DECISIONS.md): where it stands and why
- [`docs/OVERHAUL.md`](docs/OVERHAUL.md): the flash-sale engine this grew out of, now removed. The repository keeps its name

## License

MIT
