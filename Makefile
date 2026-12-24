BINARY   := flash-sale
CMD      := ./cmd/server
GO       := go
PKG      := ./...

# Load .env (if present) and export its variables to every command.
-include .env
export

.PHONY: all build run run-rail run-fakepay rush test test-integration test-proof test-chaos test-cover benchmark stampede sustained charts lint fmt vet verify fuzz tidy infra-up infra-down infra-logs load-test redis-cli psql clean help

all: tidy build

## build: compile the server binary into ./bin/
build:
	@mkdir -p bin
	$(GO) build -o bin/$(BINARY) $(CMD)

## run: run the server from the repo root (requires infra to be up)
run:
	$(GO) run $(CMD)

## run-rail: run the rail booking server (see docs/PAYMENTS.md for its settings)
run-rail:
	$(GO) run ./cmd/api

## run-fakepay: run the pretend payment provider
run-fakepay:
	$(GO) run ./cmd/fakepay

## rush: send 1,000 simulated clients at a new train and check that no berth is sold twice
rush:
	$(GO) run ./cmd/rush -clients 1000 -over 10s

## test: run unit tests with the race detector
test:
	$(GO) test -race -count=1 ./...

## test-integration: run tests against live Redis and Postgres (make infra-up first)
test-integration:
	$(GO) test -tags integration -count=1 ./internal/...

## test-chaos: run chaos tests (requires Docker)
test-chaos:
	$(GO) test -tags proof -v -timeout 20m ./proof/...

## test-proof: run the invariant and failure proof suite (requires test services)
test-proof:
	$(GO) test -tags proof -race -count=1 -timeout 20m ./proof/...

## benchmark: run the three reserve-path baselines once
benchmark:
	$(GO) test -tags benchmark -run '^$$' -bench . -benchmem -benchtime=1x ./benchmarks/...

## stampede: run the reproducible 1,000-unit k6 stampede
stampede:
	docker compose --profile load-test run --rm k6

## sustained: run the ten-minute mixed-traffic k6 scenario
sustained:
	docker compose --profile load-test run --rm -e RATE=2000 -e DURATION=10m k6

## charts: regenerate benchmark PNG charts from the checked-in summary data
charts:
	$(GO) run ./cmd/benchmarkcharts -input benchmarks/data.csv -output-dir docs/img

## test-cover: run unit tests with a coverage report
test-cover:
	$(GO) test -race -coverprofile=coverage.txt -covermode=atomic ./...
	$(GO) tool cover -html=coverage.txt -o coverage.html
	@echo "Coverage report: coverage.html"

## lint: run golangci-lint (requires golangci-lint to be installed)
lint:
	golangci-lint run $(PKG)

## fmt: format all Go source files
fmt:
	golangci-lint fmt $(PKG)

## vet: run go vet, including tagged test files
vet:
	$(GO) vet $(PKG)
	$(GO) vet -tags integration,chaos,proof $(PKG)

## verify: run the complete local quality gate
verify:
	$(GO) mod verify
	$(GO) build ./...
	$(GO) vet ./...
	$(GO) vet -tags integration,chaos,proof,benchmark ./...
	$(GO) test -race -count=1 ./...
	$(GO) test -race -tags proof -count=1 -timeout 20m ./proof/...
	$(GO) test -tags benchmark -run '^$$' ./benchmarks/...
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run ./...; \
	else \
		echo "golangci-lint not installed; CI lint job runs it separately"; \
	fi

## fuzz: run request decoder fuzzers briefly
fuzz:
	$(GO) test ./internal/api/handlers -run=^$$ -fuzz=Fuzz -fuzztime=10s

## tidy: tidy and verify go modules
tidy:
	$(GO) mod tidy
	$(GO) mod verify

## infra-up: start all Docker services (Redis, Postgres, Jaeger, Prometheus, Grafana)
infra-up:
	docker compose up -d
	@echo "Waiting for services to be ready..."
	@sleep 3
	@docker compose ps

## infra-down: stop and remove all Docker services
infra-down:
	docker compose down -v

## infra-logs: tail logs from all services
infra-logs:
	docker compose logs -f

## load-test: run k6 load test (requires infra + server to be running)
load-test:
	docker compose --profile load-test up k6

## redis-cli: open a Redis CLI shell on the primary
redis-cli:
	docker compose exec redis redis-cli

## psql: open a psql shell
psql:
	docker compose exec postgres psql -U user -d flashsale

## clean: remove build artifacts
clean:
	rm -rf bin/ coverage.txt coverage.html tmp/

## help: show this help
help:
	@grep -E '^##' Makefile | sed 's/## /  /'
