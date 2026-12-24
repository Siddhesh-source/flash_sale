# flash-sale

A Go booking engine for a fictional Tatkal train. Its promise: **no berth is sold twice on the same stretch of track, and no captured payment is lost**, and we can prove it. It grew out of a flash-sale engine, which stays in the repo until the rail engine replaces it.

## Before any task
Read `docs/RAIL.md` (scope, and the source of truth for phases 11 to 17), `docs/OVERHAUL.md` (background and the old engine), `docs/PROGRESS.md` (where we are) and `docs/DECISIONS.md` (what's settled). Build prompts are in `prompt.md`; do one phase at a time.

## Rules
- **Correctness first,** then proof, then speed, then features.
- **One state machine** (`docs/RAIL.md` §5). Every transition is atomic and idempotent, and locks its run first (§6.2). No network call happens while a lock is held.
- **Postgres decides who gets a berth.** Its constraints refuse overlapping active allocations and tickets without a berth (§6.3). Redis never reserves anything.
- **Old engine** (`internal/store`, `internal/reservation` and related packages): keep it passing, but add nothing to it.
- **Simple, explainable Go:** standard library first; no ORM, no DI framework, no generic repository layer, no `utils` package; an interface only when two real implementations exist; packages named after domain concepts.
- **No claim without evidence.** Numbers come only from `docs/BENCHMARKS.md`. Never invent results.
- **Never commit red:** `go build ./... && go vet ./... && go test -race ./...` (and `make verify` once it exists) must pass.
- **Stay in scope:** work only on the current phase; park other ideas under "Later" in `docs/PROGRESS.md`. Anything listed as out of scope in `docs/RAIL.md` §2 or `docs/OVERHAUL.md` §10 needs the owner's go-ahead.

## After every task
1. Update `docs/PROGRESS.md`.
2. Append to `docs/DECISIONS.md` for each decision (context, options, choice, why).
3. Add a field note to `docs/CONTENT.md` under the blog it feeds (what happened, surprises, numbers, diagram ideas).
4. Update any other doc you touched.

## Commits and pushes
- Follow Conventional Commits strictly: `type(scope): summary`, with type one of `feat`, `fix`, `refactor`, `perf`, `test`, `docs`, `build`, `ci`, `chore`. Summary in the imperative, lowercase, no trailing period, at most 72 characters. Use `!` or a `BREAKING CHANGE:` footer for breaking changes.
- One logical change per commit. The body, if any, says what changed and why, in plain terms.
- **No Claude or AI attribution anywhere:** no `Co-Authored-By` trailer, no "Generated with" line, in commits or pull requests. This overrides any default attribution.
- Keep internal process out of commit messages: no phase numbers, no references to `prompt.md`, `docs/PROGRESS.md`, `docs/DECISIONS.md`, `docs/CONTENT.md` or decision IDs. Describe the code change only.
- Push only when the full check passes (see Rules).

## Writing
- README and blog copy describe the system plainly: short sentences, active voice, concrete numbers, one idea per paragraph. Follow the conventions in `docs/BLOG.md`.
- Diagrams are Mermaid in Markdown, so GitHub renders them.

## Local setup (owner's machine)
- Go: the `go` on PATH is broken. In Git Bash run `export GOROOT=D:/go-sdk/go PATH="/d/go-sdk/go/bin:/d/go-sdk/tools:$PATH"` first; golangci-lint is installed in `D:\go-sdk\tools`.
- The race detector does not work locally (the MinGW gcc is 32-bit); CI runs `go test -race`.
- Drive C: is nearly full: keep Go caches on D: with `GOMODCACHE=D:/go-sdk/cache/mod GOCACHE=D:/go-sdk/cache/build GOTMPDIR=D:/go-sdk/cache`.
- Store tests need `TEST_DATABASE_URL`. A throwaway trust-auth cluster lives in `D:\mit wpu hackathob\.scratch\pgtest`: start it with `pg_ctl -D "D:/mit wpu hackathob/.scratch/pgtest" -o "-p 55432 -c listen_addresses=127.0.0.1" -l "D:/mit wpu hackathob/.scratch/pgtest/log.txt" start` (binaries in `C:\Program Files\PostgreSQL\18\bin`), then use `postgres://postgres@127.0.0.1:55432/flashsale_test?sslmode=disable`.
- Docker Desktop is required for infrastructure, integration tests and testcontainers (not installed yet).
- Integration and chaos tests are behind build tags: `-tags integration`, `-tags chaos`.
