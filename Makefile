SHELL := /bin/bash
BIN := bin/logdy
PORT ?= 8123
# docker target: history to load, whether to keep following, whether to list
# containers that are not running
TAIL ?= 1000
FOLLOW ?= 1
ALL ?= 0
LINES ?= 100000
# spread the generated lines over the past two months, with incidents
SPREAD ?= 60d
BUFFER_SIZE ?= 256M
MAX_MESSAGES ?= 200000
RATE ?= 3

.DEFAULT_GOAL := help

.PHONY: help setup ui build dev docker logs demo test test-e2e coverage check fmt clean

help: ## show this help
	@grep -E '^[a-zA-Z0-9_-]+:.*?## ' $(MAKEFILE_LIST) \
		| awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'
	@echo
	@echo "  make dev PORT=9000 LINES=50000 RATE=10 SPREAD=7d"

setup: ## install Go modules and UI dependencies
	go mod download
	cd ui && npm ci

ui: ## build the Web UI into http/assets (embedded by the Go binary)
	cd ui && npm run build

build: ## build the logdy binary into bin/logdy
	go build -o $(BIN) .

dev: ## build everything, generate logs and serve the UI locally
	@PORT=$(PORT) LINES=$(LINES) RATE=$(RATE) SPREAD=$(SPREAD) BUFFER_SIZE=$(BUFFER_SIZE) MAX_MESSAGES=$(MAX_MESSAGES) ./scripts/dev.sh

# Reading the local Docker daemon: `make docker` opens the picker, or name the
# containers with CONTAINERS="api db". TAIL is the history to load ("all" for
# everything), FOLLOW=0 loads it once and stops.
docker: build ## stream local Docker containers into the UI (CONTAINERS="api db")
	@$(BIN) docker --port $(PORT) --tail $(TAIL) \
		$(if $(filter 0,$(FOLLOW)),--no-follow,) \
		$(if $(filter 1,$(ALL)),--all,) \
		$(CONTAINERS)

logs: ## write a random log file to .dev/app.log
	@mkdir -p .dev
	go run ./tools/genlogs -out .dev/app.log -lines $(LINES) -spread $(SPREAD)

demo: build ## run the built-in demo mode (random data, no file needed)
	@$(BIN) demo

test: ## Go tests and UI unit tests
	go test ./...
	cd ui && npm test

test-e2e: ## end-to-end suites (Go binary and Playwright)
	go test ./tests/ -count=1 -timeout 300s
	cd ui && npx playwright test

check: ## everything CI runs, so a green here means a green PR
	go test ./...
	./scripts/coverage.sh 95
	go test ./tests/ -count=1 -timeout 300s
	cd ui && npm test
	@$(MAKE) --no-print-directory ui
	@test -z "$$(git status --porcelain http/assets)" || ( \
		echo "http/assets is out of date: the rebuilt UI must be committed"; \
		git status --porcelain http/assets | head -20; exit 1)
	cd ui && npx playwright test

coverage: ## fail if backend statement coverage drops below 95%
	./scripts/coverage.sh

fmt: ## format Go sources
	gofmt -w $$(find . -name '*.go' -not -path './ui/node_modules/*')

clean: ## remove build artifacts, generated logs and test output
	rm -rf bin .dev ui/playwright-report ui/test-results
