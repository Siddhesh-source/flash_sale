# Benchmarks

**Two engines, never compared.** The first part measures the flash-sale engine, which has been removed. Its commands work only on commit `f61c9f2` or earlier. The rail engine is at the end.

This file contains only measurements that have been run from the commands below. The latest hosted fairness run is GitHub Actions `50008533371` on commit `ff2afa3`, using an Ubuntu runner, Go 1.27, Redis 7, Postgres 16 and k6 0.50.0.

## Reproduce

Prerequisites: Docker, `docker compose`, k6 (the compose profile supplies k6), Go, and a running API built from this checkout.

For a clean hosted run, use the GitHub Actions **Benchmarks** workflow (`workflow_dispatch`). It provisions Redis and Postgres, starts the API, runs each baseline and stampede three times by default, samples process memory and goroutines, and uploads the raw files as an artifact. Set `rate=50000`, `duration=10s`, `mode=stampede`, and `runs=3` for the publication scenario. For sustained mixed traffic, use `rate=2000`, `duration=10m`, `mode=mixed`, and `runs=1`.

```bash
cp .env.example .env
make infra-up
make run
make stampede
make sustained
```

The stampede uses 1,000 units and k6's `constant-arrival-rate` executor. Defaults are 50,000 iterations per second for 10 seconds, with up to 50,000 VUs. For a smaller local rehearsal:

```bash
docker compose --profile load-test run --rm \
  -e RATE=100 -e DURATION=30s -e PREALLOCATED_VUS=100 -e MAX_VUS=500 \
  k6
```

Each run writes `k6/results.json`. The final API response is checked for non-negative available and reserved stock and `available + reserved <= total`.

The reserve-path baselines use the same Postgres schema and sale shape:

```bash
TEST_DATABASE_URL='postgres://...' TEST_REDIS_URL='redis://...' make benchmark
```

The benchmark package measures:

1. Postgres `SELECT ... FOR UPDATE` followed by an update in one transaction.
2. Postgres conditional `UPDATE ... WHERE held + sold < total_stock`.
3. The production Redis gate followed by the Postgres reservation transition.

Run each implementation three times with the same machine and database settings. Record the median `ns/op`, operations per second and p50/p95/p99 latency from k6. Save each raw JSON file beside the report, for example `docs/raw/k6-stampede-2026-12-16-run1.json`; generated raw results are intentionally not committed by the harness.

## Result table

| Scenario | Runs | Median | P50 | P95 | P99 | Oversold | Host / versions |
|---|---:|---:|---:|---:|---:|---:|---|
| 1,000-unit stampede | 3 | 60,025 req/run | 140.45 ms | 347.40 ms | 470.59 ms | 0 | Ubuntu hosted runner; k6 0.50.0 |
| Postgres row-lock baseline | 3 | 2,186.32 ops/s | — | — | — | — | AMD EPYC 9V45, 96 cores |
| Postgres conditional baseline | 3 | 5,710.73 ops/s | — | — | — | — | AMD EPYC 9V45, 96 cores |
| Redis gate + Postgres | 3 | 2,270.38 ops/s | — | — | — | — | AMD EPYC 9V45, 96 cores |
| Ten-minute sustained mixed traffic | 1 | 1,200,001 iterations; 1,983.44/s | 0.40 ms | 0.84 ms | 2.65 ms | 0 | Ubuntu hosted runner; 2,000/s offered |

| 2x overload, shedding on | 1 | 119,316 requests; 3,406/s | — | — | 116.71 ms admitted | 0 | Ubuntu hosted runner; 4,000/s offered |
| 2x overload, shedding off | 1 | 120,326 requests; 3,428/s | — | — | 82.57 ms admitted | 0 | Ubuntu hosted runner; 4,000/s offered |

> **The three reserve baselines are not like for like.** Both Postgres baselines only update a stock counter. The Redis gate + Postgres path also creates a reservation, checks idempotency and writes an event. The gap between them does not measure the cost of Redis.

The stampede target was 50,000 arrivals/s. The hosted runner completed a median 5,889.50 iterations/s and dropped 441,537 iterations because the API saturated; this is a capacity observation, not a claim of 50,000 served requests/s. All three runs reported zero failed checks and zero oversold stock. The raw JSON and baseline text are retained in artifact `benchmark-results-49873978801`.

The sustained run used 80% reserve requests and 20% sale reads for ten minutes. It completed 1,200,001 iterations at 1,983.44 iterations/s. The final stock check passed with zero oversold stock, and all 959,977 reserve-path checks reported no server errors. Process telemetry sampled every 30 seconds: goroutines rose from 27 during startup to a stable 1,027–1,030 under load; resident memory rose from 29.3 MiB during startup and then remained between 79.9 and 88.9 MiB. The raw results and telemetry are retained in artifact `benchmark-results-49883955028`.

![Reserve throughput chart](img/benchmark-throughput.png)

![Stampede latency chart](img/benchmark-latency.png)

![Overload admitted P99 chart](img/overload-admitted-p99.png)

The overload comparison used the same sale shape and 4,000 arrivals/s in both runs. Shedding produced 5,439 fast `503` responses in the first run; the dedicated shed-response P99 was 138.75 ms. Both runs completed with zero unexpected server-error checks and zero oversold stock. The single-key reserve baseline measured 2,833 ops/s, while 16 independent sale keys measured 3,809 ops/s. Since the latter also removes Postgres row contention, this is not sufficient evidence that Redis itself needs sharding.

## Fairness run

The fairness workload is reproducible with `mode=fairness`, `runs=1`, `vus=20`, and a 25-second duration in the hosted Benchmarks workflow. Run `50008533371` completed with 10/20 successful human reserve attempts (50%), 0/21,760 successful bot attempts (0%), and 21,782/21,782 bounded-response checks passing. Humans solve the admission proof; the benchmark also records the existing direct-reserve compatibility path when a legitimate user has already been promoted. Earlier runs `49895031984`, `49895167232`, and `49895504072` stopped before execution because Docker Hub returned HTTP `429` while pulling service images.

## Rail engine (local, preliminary)

Measured on 2026-12-24 on a laptop (AMD Ryzen 7 7435HS, 24 GB, Windows 11) with Go 1.27.1 and PostgreSQL 18, both on the same machine. These guide the design. Hosted numbers come later and should be used for any public claim.

```bash
DATABASE_URL='postgres://...' go run ./cmd/rush -clients 1000 -over 10s
```

One run of 72 berths and 6 legs, random journeys, parties of 1 to 4, one hold per client, 10% released at once, 20 warm connections. Latency counts from the intended arrival, so waiting for a connection is included. There is no waiting room in front.

| Arrivals | Repeats | Held | Hold P50 | Hold P99 | Refused | Refusal P99 | Failed | Double-sold |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| 100/s (rated admission rate) | 3 | 105 to 113 | 4.7 to 8.4 ms | 7.9 to 13.4 ms | 887 to 895 | 2.9 to 8.7 ms | 0 | 0 |
| 300/s | 1 | 114 | 98 ms | 239 ms | 2,886 | 156 ms | 0 | 0 |
| 1,000/s (no admission control) | 1 | 123 | 285 ms | 1.73 s | 9,877 | 5.77 s | 0 | 0 |

At 1,000/s the engine answered 632 requests/s and fell behind. The waiting room exists to prevent that load.

With cold connections, two runs at 100/s had a hold P99 of about 840 ms.

**After accounts and client limits were added** (same day, same laptop, 1 run at 100/s): 108 held, hold P50 3.1 ms and P99 5.0 ms, refusal P99 2.5 ms, 0 failed, 0 double-sold. This still measures the engine alone, not the HTTP API.

### Choosing berths

Measured on 2026-12-25 on the same laptop. No database: this compares only the choice.

```bash
make bench
```

2,000 simulated trains for each row, 6 legs, parties of 1 to 4. Each passenger needs a lower berth with a chance of 15%. All three ways get the same requests. "Now" is `chooseBerths`. "Tightest gap" is what it replaced, and "first fit" takes the first free berth. Both are kept in the tests for this comparison.

**Groups in one bay, and lower berths for the people who need them:**

| Demand | Groups: now | Tightest gap | First fit | Lower: now | Tightest gap | First fit |
|---|---:|---:|---:|---:|---:|---:|
| 75 parties, 1 coach | 92.99% | 85.01% | 67.16% | 99.35% | 38.10% | 37.67% |
| 150 parties, 1 coach | 89.22% | 83.91% | 65.37% | 98.52% | 37.86% | 37.70% |
| 150, end to end | 90.08% | 92.38% | 70.12% | 97.28% | 37.69% | 37.45% |
| 300 parties, 2 coaches | 89.89% | 87.70% | 63.10% | 99.32% | 37.77% | 37.61% |
| 300, 2 coaches, end to end | 90.13% | 93.11% | 67.45% | 98.23% | 37.77% | 37.53% |
| 1,000 parties, 1 coach | **86.64%** | 83.92% | 64.69% | 98.16% | 37.77% | 37.58% |
| 1,000, 1 in 5 gives its berths back | **84.89%** | 78.64% | 58.59% | **96.40%** | 37.83% | 37.55% |

**What it costs.** Seat-legs sold, and journeys of 4 legs or more that were served:

| Demand | Sold: now | Tightest gap | First fit | Long: now | Tightest gap | First fit |
|---|---:|---:|---:|---:|---:|---:|
| 75 parties, 1 coach | 78.52% | 78.95% | 78.80% | 74.99% | 75.96% | 75.79% |
| 150 parties, 1 coach | 89.71% | 89.87% | 89.75% | 38.30% | 38.85% | 38.69% |
| 150, end to end | 86.89% | 87.05% | 86.91% | 22.35% | 22.49% | 22.47% |
| 300 parties, 2 coaches | 90.65% | 90.68% | 90.65% | 38.93% | 39.25% | 39.17% |
| 300, 2 coaches, end to end | 87.68% | 87.77% | 87.71% | 22.36% | 22.49% | 22.47% |
| 1,000 parties, 1 coach | 99.95% | 99.95% | 99.95% | 5.75% | 5.84% | 5.81% |
| 1,000, 1 in 5 gives its berths back | 99.72% | 99.72% | 99.73% | 6.89% | 7.08% | 6.94% |

"End to end" means that journeys cluster at the ends of the route, as real ones do. The other rows use random journeys.

| Target | Result |
|---|---|
| At least 88% of groups in one bay | **Met** up to 300 parties. **Missed** with 1,000 parties for one coach: 86.64%, and 84.89% when some give their berths back |
| At least 97% of needed lower berths | **Met**, except 96.40% when some give their berths back |
| At most 0.5 points fewer seat-legs sold | **Met.** The most is 0.43 points |
| At most 1 ms at P99 for four coaches | **Met:** 257 µs |

- **It is not better everywhere.** With journeys that cluster at the ends, the old way kept 2 to 3 points more groups together, because a tight gap also keeps bays whole. The new way gives those points to people who need a lower berth.
- **Nobody sells more by choosing well.** The three ways differ by less than half a point of seat-legs.
- Tried and dropped: keeping whole bays free for groups. It gained 0.1 to 0.2 points of groups in one bay.

### Holds over many trains, local

Measured on 2026-12-25 on the same laptop, engine and database only. 32 workers each hold berths and give them back. Three repeats. Each step also saves a new user and a release, so a hold alone is cheaper than this suggests.

```bash
go test -run '^$' -bench BenchmarkHolds -benchtime 8s -count 3 ./internal/booking
```

| | Holds a second | P99 |
|---|---:|---:|
| Everyone wants one train | 166 to 175 | 264 to 637 ms |
| Spread over 100 trains | 1,411 to 1,628 | 20 to 31 ms |

One train is the limit, because its bookings take turns. The queue admits 100 people a second for all trains together, which is below what the busiest single train can take.

**A slow start, found here.** The first runs managed only 278 to 650 holds a second over 100 trains. Connections had planned their queries while the table of berths was empty, so every hold read all of it: 146,000 full reads. Adding berths now also refreshes the statistics, and connections plan again.

**Disk:** a date has 200 runs and 28,800 berths and takes about 7 MB before anyone books. Runs are kept, so that is about 210 MB a month.

### Rated load, hosted

Measured on 2026-12-24 at commit 6df40e4. Raw results: [`docs/results/2026-12-24`](results/2026-12-24).

10,000 clients go through the real HTTP API for one run of 72 berths: 9,000 people arrive over 10 seconds, booking opens halfway, and 1,000 bots are there from the start. The queue admits 100 per second. Each run had its own GitHub runner with 4 processors. Clients, server, Postgres 18 and Redis 7 shared it.

```bash
# The server, with fakepay running (docs/PAYMENTS.md):
RUSH_BOTS=0 PROOF_BITS=8 make run
# The crowd:
DATABASE_URL='postgres://...' make load
```

| Target | Run 1 | Run 2 | Run 3 | |
|---|---:|---:|---:|---|
| Berths sold twice: 0 | 0 | 0 | 0 | **Met** |
| Payments without a place: 0 | 0 of 93 | 0 of 107 | 0 of 98 | **Met** |
| Requests answered: 99.9% | 100% of 344,335 | 100% of 337,013 | 100% of 344,529 | **Met** |
| Hold P99: under 500 ms | 60 ms | 354 ms | 78 ms | **Met** |
| Webhook reply P99: under 1 s | 10 ms or less | 100 ms or less | 10 ms or less | **Met** |
| Capture to ticket P99: under 5 s | 45 ms | 208 ms | 52 ms | **Met** |
| Deadline to berth free P99: under 5 s | 0.99 s | 0.98 s | 0.99 s | **Met** |

| | Run 1 | Run 2 | Run 3 |
|---|---:|---:|---:|
| Processor | EPYC 9V45 | EPYC 7763 | Xeon 8370C |
| Hold P50 | 4.7 ms | 197 ms | 10.8 ms |
| First refusal after opening | 3.1 s | 3.4 s | 3.1 s |
| People who got berths, of 9,000 | 41 | 58 | 51 |
| Bots that got berths, of 1,000 | 50 | 43 | 42 |

What this does not show:

- Three runs on shared machines are a small sample. Run 2 used up its processors while people arrived, and has the least room to spare.
- 99.9% is a target over 30 days. These runs last two minutes and only show that nothing failed in them.
- Overdue money is covered by tests, not by this load.
- The proof of work was easier than in production (8 bits, not 14), because the clients share the server's machine.
- **Bots do well.** They were a tenth of the crowd and got about half the berths.

### With the queue and without it

The same crowd, with the queue admitting 100 per second (the three runs above) or 10,000 per second.

| | Queue | No queue |
|---|---:|---:|
| Hold P99 | 60 to 354 ms | 2.8 s |
| Capture to ticket P99 | 45 to 208 ms | 16.6 s |
| Webhook reply P99 | 100 ms or less | over 2.5 s |
| Berths sold twice, payments without a place | 0 | 0 |
| People who got berths | 41 to 58 | 2 |
| Bots that got berths | 42 to 50 | 88 |

Without the queue the engine stays correct but misses three targets, and people get almost nothing. The queue is what keeps the load down, so there is no load shedding.

With ten coaches (720 berths) and the queue, hold P99 was 32 ms and nothing was sold twice.

### What made holds slow

| Version | Hold P99, three runs each |
|---|---|
| First (950b312) | 2.96 s, 2.98 s, 2.96 s |
| The same code, measured again (0dcf0f3) | 4.63 s, 0.10 s, 1.08 s |
| New accounts do not wait for the disk (0687b26) | 2.38 s, 1.98 s, 0.08 s |
| Fewer round trips (6df40e4) | 0.06 s, 0.35 s, 0.08 s |

Hosted machines differ, so single runs can mislead. The samples of what connections wait for were the better guide: first the disk, then the run lock.

### Local trials

The laptop has no real Redis, only miniredis, which needs 3.6 ms for one look at a queue of 10,000 and does one at a time. Before the changes above, trials there missed targets: with 10,000 clients 15% of requests failed and hold P99 was 3.0 s. They do not describe the system.

### A crowd of a million, local

Measured on 2026-12-24 and 2026-12-25 with the code of commit a42b677. Raw results: [`docs/results/2026-12-25-million`](results/2026-12-25-million).

One laptop (AMD Ryzen 7 7435HS, 24 GB, Windows 11) ran everything: the visitors, one server, PostgreSQL 18, the payment provider and miniredis in place of Redis. Each column is **one run** of 72 berths. The queue starts 100 turns a second. A tenth of the visitors are bots on 20 addresses. Nine tenths of the arrival time lies before opening.

```bash
# The server, with fakepay running:
TRUSTED_PROXIES=127.0.0.0/8 RUSH_BOTS=0 PROOF_BITS=8 make run
# The crowd:
go run ./cmd/load -people 900000 -bots 100000 -over 480s -patience 16m
```

| | 10,000 | 100,000 | 1,000,000 | Target |
|---|---:|---:|---:|---|
| People, bots wanted | 9,000 and 1,000 | 90,000 and 10,000 | 900,000 and 100,000 | |
| Arrive over | 30 s | 45 s | 480 s | |
| Queue tickets given out | 10,000 | 91,445 | 845,243 | |
| Berths sold twice | 0 | 0 | 0 | 0, **met** |
| Payments without a place | 0 of 90 | 0 of 101 | 0 of 85 | 0, **met** |
| Requests to the server | 26,893 | 191,190 | 1,714,204 | |
| Failed requests | 0 | 0 | 1 | 0.1%, **met** |
| Hold P99 | 23 ms | 33 ms | 47 ms | 500 ms, **met** |
| Capture to ticket P99 | 23 ms | 15 ms | 20 ms | 5 s, **met** |
| Looks at the status | 78,885 | 414,660 | 11,555,810 | |
| Looks that reached the server | 990 | 1,662 | 9,615 | |
| The same, each second | about 20 | about 20 | about 20 | the same, **met** |
| Holds won by bots | 3 of 92 | 0 of 103 | 0 of 85 | 2%, met from 100,000 up |

**Waiting costs the server the same at every size.** Each of 20 simulated cache locations asks once a second.

What this does not show:

- **Not everyone got a ticket.** Bots wanted 100,000 places and the limits let them have 9,272. Of the people, 64,029 came after opening, saw that the train was full and never joined.
- It is not a million open connections, and not a million requests in one second. New visitors came at about 1,900 a second.
- The load tool plays the CDN. No real one was tested.
- One run of each size on one laptop. Real Redis was not used, and an earlier attempt at a million was stopped because the stand-in froze while it expired old keys. It now expires them rarely.
- The proof of work was easier than in production (8 bits, not 14).
- Three in four people leave when no berth fits, and the fourth wants the waitlist. That is our guess. If people stayed, the queue would drain more slowly.

### What bots gain with more addresses

100,000 visitors, 10,000 of them bots. One run each, so expect the last column to move by several points.

| Bot addresses | Pause in each turn | Holds | Won by bots |
|---:|---|---:|---:|
| 20 | 10 s | 103 | 0 (0%) |
| 1,000 | none | 82 | 12 (15%) |
| 1,000 | 10 s | 102 | 9 (9%) |
| 10,000, one each | none | 95 | 43 (45%) |
| 10,000, one each | 10 s | 98 | 22 (22%) |

The limits do not stop bots. They make them buy addresses. With an address each, bots are still about twice as lucky as people, because they press the button first when the pause ends. The two runs without the pause also had about 1% of requests refused, because the load tool opened too many connections at once; their raw files were not kept.

## Page weight and speed (2026-12-25)

`web/tests/speed.spec.ts`, one run on one laptop, with an empty cache each time. The browser imitates a mid-range phone: processor slowed four times, 1.6 Mbit/s down, 150 ms delay. The test fails above 150 kB of compressed script or 2.5 s to the main content.

| Page | Script, compressed | Main content |
|---|---:|---:|
| `/search` | 75.6 kB | 1.50 s |
| `/trains` | 78.1 kB | 1.75 s |
| `/trains/{run}` | 80.8 kB | 0.83 s |

React is most of the script. Real phones and networks were not measured.

## Guests in one lane or three (2026-12-25)

900 people and 100 bots, all guests, arrive over five seconds for one coach of 72 berths. The bots share two addresses. One laptop, `cmd/load`, fakepay and a stand-in Redis, two runs each.

| Guests wait in | Berths won by 900 people | Berths won by 100 bots |
|---|---:|---:|
| One lane, whatever their address | 88 and 91 | 11 and 12 |
| Three lanes, a crowded address behind the others | 104 and 103 | 4 and 0 |

No berth was sold twice and no payment was lost in any run. Two runs of a small crowd show the direction, not a precise rate.
