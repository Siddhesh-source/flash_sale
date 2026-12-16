# Benchmarks

This file contains only measurements that have been run from the commands below. The repository currently contains the harness and scenarios; result tables stay marked `pending` until a run records raw output on a named machine.

## Reproduce

Prerequisites: Docker, `docker compose`, k6 (the compose profile supplies k6), Go, and a running API built from this checkout.

For a clean hosted run, use the GitHub Actions **Benchmarks** workflow (`workflow_dispatch`). It provisions Redis and Postgres, starts the API, runs each baseline and stampede three times, and uploads the raw files as an artifact. Set `rate=50000` and `duration=10s` for the publication scenario.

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
| 1,000-unit stampede | pending | pending | pending | pending | pending | pending | pending |
| Postgres row-lock baseline | pending | pending | pending | pending | pending | pending | pending |
| Postgres conditional baseline | pending | pending | pending | pending | pending | pending | pending |
| Redis gate + Postgres | pending | pending | pending | pending | pending | pending | pending |
| Ten-minute sustained mixed traffic | pending | pending | pending | pending | pending | pending | pending |

No performance claim is copied into the README until this table has measured values and the corresponding raw JSON is available.
