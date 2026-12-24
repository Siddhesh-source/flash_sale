GO := go

# Load .env (if present) and export its variables to every command.
-include .env
export

.PHONY: run run-fakepay rush test verify lint fmt tidy infra-up infra-down psql help

## run: run the booking server and its page (see docs/PAYMENTS.md for its settings)
run:
	$(GO) run ./cmd/api

## run-fakepay: run the pretend payment provider
run-fakepay:
	$(GO) run ./cmd/fakepay

## rush: send 1,000 simulated clients at a new train and check that no berth is sold twice
rush:
	$(GO) run ./cmd/rush -clients 1000 -over 10s

## test: run the tests with the race detector (needs TEST_DATABASE_URL and TEST_REDIS_URL)
test:
	$(GO) test -race -count=1 ./...

## verify: run the complete quality gate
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
