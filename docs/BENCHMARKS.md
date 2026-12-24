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

### Choosing berths: best fit against first fit

Measured on 2026-12-24 on the same laptop. No database: this compares only the choice.

```bash
make bench
```

3,000 simulated trains for each row, 72 berths and 6 legs, random journeys, parties of 1 to 4. Both ways get the same requests.

| Demand | Choice | Seat-legs sold | Long journeys served | Groups in one bay |
|---|---|---:|---:|---:|
| 150 parties | best fit | 89.93% | 38.86% | 83.85% |
| 150 parties | first fit | 89.79% | 38.67% | 65.53% |
| 1,000 parties | best fit | 99.96% | 5.85% | 83.85% |
| 1,000 parties | first fit | 99.96% | 5.82% | 64.74% |
| 1,000 parties, 1 in 5 gives its berths back | best fit | 99.76% | 7.10% | 78.59% |
| 1,000 parties, 1 in 5 gives its berths back | first fit | 99.76% | 6.96% | 58.53% |

A long journey is 4 legs or more. **Best fit does not sell noticeably more.** Its real gain is that groups sit together more often.

### Targets

These are the targets in `docs/RAIL.md` §15. The rated load is 10,000 clients over 10 seconds for one run, admitted at 100 per second.

```bash
RUSH_BOTS=0 PROOF_BITS=8 make run   # with fakepay
DATABASE_URL='postgres://...' make load
```

| Target | Result |
|---|---|
| Berths sold twice: 0 | **Not measured at rated load yet.** 0 in every run so far |
| Payments without a place: 0 | **Not measured at rated load yet.** 0 in every run so far |
| Requests answered: 99.9% | **Not measured yet** |
| Hold P99 for admitted users: under 500 ms | **Not measured yet over HTTP.** The engine alone met it, see above |
| Webhook reply P99: under 1 s | **Not measured yet** |
| Capture to ticket P99: under 5 s | **Not measured yet** |
| Deadline to berth free P99: under 5 s | **Not measured yet** |

The laptop cannot measure these. It has no real Redis, only miniredis, which needs 3.6 ms for one look at a queue of 10,000 and does one at a time. Local trials missed targets: with 10,000 clients 15% of requests failed and the hold P99 was 3.0 s; with 2,000 clients 7% failed and it was 4.6 s. The server log for the larger trial shows timeouts waiting for a Redis connection. Whether a real Redis fixes this is not shown yet. The Benchmarks workflow runs the same command with Redis 7 and Postgres 18.
