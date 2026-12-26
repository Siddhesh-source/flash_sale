GO := go

# Load .env (if present) and export its variables to every command.
-include .env
export

.PHONY: web web-check web-test run run-seki run-fakepay run-fakeid rush record site test verify guards load bench lint fmt tidy infra-up infra-down psql help

## web: build the pages, which the server then carries (needs Node 22.18 or later)
web: web/node_modules
	cd web && npm run build

web/node_modules: web/package.json web/package-lock.json
	cd web && npm ci
	touch web/node_modules

## web-check: check that the generated types fit api/rail.yaml and that everything compiles
web-check: web/node_modules
	cd web && npm run check

## web-test: drive the pages in a browser (needs TEST_DATABASE_URL, TEST_REDIS_URL and make web)
web-test: web/node_modules
	cd web && npx playwright install --only-shell chromium && npm test

## run: run the booking server and its page (see docs/PAYMENTS.md for its settings)
run:
	$(GO) run ./cmd/api

## run-fakepay: run the pretend payment provider
run-fakepay:
	$(GO) run ./cmd/fakepay

## run-fakeid: run a pretend Google for trying sign-in
run-fakeid:
	$(GO) run ./cmd/fakeid

## rush: send 1,000 simulated clients at a new train and check that no berth is sold twice
rush:
	$(GO) run ./cmd/rush -clients 1000 -over 10s

## record: record one rush from a running server for the static site (commit first)
record:
	$(GO) run ./cmd/record -commit "$$(git rev-parse HEAD)"

## site: build the static site, which plays the recording, in _site
site: web/node_modules
	cd web && npm run site

## test: run the tests with the race detector (needs TEST_DATABASE_URL and TEST_REDIS_URL)
test:
	$(GO) test -race -count=1 ./...

## verify: run the complete quality gate; a missing database, Redis or Node fails it
verify: export CI = true
verify:
	$(GO) mod verify
	$(GO) build ./...
	$(GO) vet ./...
	$(GO) test -race -count=1 ./...
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run ./...; \
	else \
		echo "golangci-lint not installed; CI lint job runs it separately"; \
	fi

## guards: remove each guard in a copy of the code; a test must notice every time
guards:
	$(GO) run ./cmd/guards

## load: send 10,000 clients through a running server (needs fakepay and RUSH_BOTS=0)
load:
	$(GO) run ./cmd/load

## bench: compare best fit with first fit
bench:
	$(GO) test -run '^$$' -bench BerthChoice -benchtime 3000x ./internal/booking

## lint: run golangci-lint
lint:
	golangci-lint run ./...

## fmt: format all Go source files
fmt:
	golangci-lint fmt ./...

## tidy: tidy and verify go modules
tidy:
	$(GO) mod tidy
	$(GO) mod verify

## infra-up: start Postgres and Redis
infra-up:
	docker compose up -d --wait

## infra-down: stop Postgres and Redis and delete their data
infra-down:
	docker compose down -v

## psql: open a psql shell
psql:
	docker compose exec postgres psql -U user -d flashsale

## help: show this help
help:
	@grep -E '^##' Makefile | sed 's/## /  /'

## run-seki: count requests for all servers together (needs Redis; then set SEKI_ADDRESS=127.0.0.1:8094 and SEKI_TOKEN=seki_local)
run-seki:
	$(GO) run github.com/Siddhesh-source/seki/cmd/seki@$$($(GO) list -m -f '{{.Version}}' github.com/Siddhesh-source/seki) -config deploy/seki/seki.json
