SHELL := /bin/bash
BIN := bin/logdy
PORT ?= 8123
# docker target: history to load, whether to keep following, whether to list
# containers that are not running
TAIL ?= 1000
FOLLOW ?= 1
ALL ?= 0
# service target: sources to attach at startup ("nginx pm2" or "nginx,pm2"),
# AUTO=1 attaches every readable source
SOURCES ?=
AUTO ?= 0
LINES ?= 100000
# spread the generated lines over the past two months, with incidents
SPREAD ?= 60d
BUFFER_SIZE ?= 256M
MAX_MESSAGES ?= 200000
RATE ?= 3
# release target: the version to cut (required, e.g. VERSION=0.21.0)
VERSION ?=

comma := ,
empty :=
space := $(empty) $(empty)
SOURCES_CSV = $(subst $(space),$(comma),$(strip $(SOURCES)))

.DEFAULT_GOAL := help

.PHONY: help setup ui build dev docker service detect sources-demo logs demo test test-e2e coverage check fmt clean release bench bench-baseline

help: ## show this help
	@grep -E '^[a-zA-Z0-9_-]+:.*?## ' $(MAKEFILE_LIST) \
		| awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'
	@echo
	@echo "  make dev PORT=9000 LINES=50000 RATE=10 SPREAD=7d"
	@echo "  make service SOURCES=\"nginx pm2\" AUTO=1"
	@echo "  make release VERSION=0.21.0"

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

# Native log sources: `make service` detects docker, pm2, nginx, apache,
# mongodb, kubernetes files, syslog and custom files on this host and streams
# the attached ones into the UI. Attach from the browser (sources panel) or
# name them with SOURCES="nginx pm2". AUTO=1 attaches every readable source
# at startup instead.
service: build ## detect and stream local log sources into the UI (SOURCES="nginx pm2")
	@$(BIN) service --port $(PORT) \
		$(if $(SOURCES_CSV),--attach $(SOURCES_CSV),) \
		$(if $(filter 1,$(AUTO)),--auto,)

detect: build ## print the log-source detection report for this host and exit
	@$(BIN) service --detect-only

# Demo container: nginx + pm2-style + mongodb-style + rsyslog-style + custom
# app logs in one box, with `logdy service --auto` streaming all of them —
# open http://localhost:$(PORT) and the sources panel is full.
sources-demo: ## build and run a demo container full of detectable log sources
	docker build -f dev/sources-demo/Dockerfile -t logdy-sources-demo .
	docker run --rm -p $(PORT):8080 logdy-sources-demo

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
	./scripts/bench.sh --allocs
	go test ./tests/ -count=1 -timeout 300s
	cd ui && npm test
	@$(MAKE) --no-print-directory ui
	@test -z "$$(git status --porcelain http/assets)" || ( \
		echo "http/assets is out of date: the rebuilt UI must be committed"; \
		git status --porcelain http/assets | head -20; exit 1)
	cd ui && npx playwright test

coverage: ## fail if backend statement coverage drops below 95%
	./scripts/coverage.sh

bench: ## compare backend benchmarks against bench/baseline.txt (a regression fails)
	./scripts/bench.sh

bench-baseline: ## record a new benchmark baseline (after an intended change)
	./scripts/bench.sh --write

fmt: ## format Go sources
	gofmt -w $$(find . -name '*.go' -not -path './ui/node_modules/*')

# Cutting a release: `make release VERSION=0.21.0` runs the local half of the
# README's Releasing section — rebuild the embedded UI, bump the version in
# the `release` file and the README line, build every binary, commit and tag —
# and prints the two remote commands (push and GitHub release). Run
# `make check` first: a green `release` is not a green CI.
release: ## prepare a release: UI build, version bump, binaries, commit + tag (VERSION=x.y.z)
	@test -n "$(VERSION)" || { echo "usage: make release VERSION=x.y.z"; exit 1; }
	@set -e; \
	v="$(VERSION)"; v="$${v#v}"; \
	if ! echo "$$v" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$$'; then \
		echo "VERSION must look like 0.21.0 (got: $(VERSION))"; exit 1; \
	fi; \
	if [ -n "$$(git status --porcelain)" ]; then \
		echo "working tree is not clean — commit or stash first"; exit 1; \
	fi; \
	echo "==> Rebuilding the embedded UI (http/assets)"; \
	(cd ui && npm ci && npm run build); \
	echo "==> Bumping version to $$v"; \
	printf 'ghr v%s bin/\n' "$$v" > release; \
	d="$$(date +'%d %B %Y' | sed 's/^0//')"; \
	awk -v v="$$v" -v d="$$d" '/^### Latest version: / { print "### Latest version: " v " (" d ") - [Release notes](https://github.com/logdyhq/logdy-core/releases/tag/v" v ")"; next } { print }' README.md > README.md.tmp && mv README.md.tmp README.md; \
	echo "==> Building binaries for every architecture"; \
	./build_across "$$v"; \
	./scripts/build_rpi.sh "$$v"; \
	echo "==> Committing and tagging v$$v"; \
	git add -A; \
	git commit -m "v$$v"; \
	git tag "v$$v"; \
	echo; \
	echo "Release v$$v is prepared. Two commands left (the tag publishes the docker image):"; \
	echo "  git push origin main --tags"; \
	echo "  gh release create v$$v bin/* --title v$$v"

clean: ## remove build artifacts, generated logs and test output
	rm -rf bin .dev ui/playwright-report ui/test-results
