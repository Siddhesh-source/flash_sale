# Progress

Current phase: **Phase 1: Honest and green** (not started). Phases and prompts: `docs/OVERHAUL.md` §9 and `prompt.md`.

| # | Phase | Status | Notes |
|---|---|---|---|
| 0 | Audit and plan | Done (2026-12-16) | Audit in `docs/OVERHAUL.md` §2; docs, prompts and blog plan written |
| 1 | Honest and green | Not started | |
| 2 | Data model and Postgres invariant | Not started | |
| 3 | Redis gate and reserve/confirm/release | Not started | |
| 4 | Expiry, reconciler, outbox, payment saga | Not started | |
| 5 | Identity and API contract | Not started | |
| 6 | Proof suite | Not started | |
| 7 | Benchmarks | Not started | |
| 8 | Reliability add-ons | Not started | |
| 9 | Fairness and abuse add-ons | Not started | |
| 10 | Control room, deploy and polish | Not started | |

## Blog status

| Post | Status |
|---|---|
| 1. Seven ways my flash sale oversold | Draft ready; publish after phases 3 and 4 |
| 2. One state machine, enforced twice | Outline and diagrams |
| 3. The safety net that oversold | Outline and diagrams |
| 4. Proving it never oversells | Outline and diagrams |
| 5. 50,000 users, 1,000 items | Outline and diagrams |

## Later

Ideas parked for after the current phase. Nothing here is built without moving it into a phase first.

- *(empty)*

## Log

- **2026-12-16:** Audited commit `4413eb8`: it doesn't build (B1–B5), seven overselling bugs (C1–C7), and it can't complete a purchase. Wrote `docs/OVERHAUL.md`, `prompt.md`, `CLAUDE.md`, `docs/BLOG.md`, `docs/CONTENT.md` and `docs/DECISIONS.md`.
