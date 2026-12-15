#!/usr/bin/env bash
#
# Runs the backend hot-path benchmarks and compares them with
# bench/baseline.txt, so a change that costs time, bytes or allocations is
# visible before it ships.
#
#   ./scripts/bench.sh            compare; a regression exits non-zero
#   ./scripts/bench.sh --write    record a new baseline (after an intended change)
#   ./scripts/bench.sh --allocs   allocations and bytes only (another machine)
#
# Timings are only compared on the machine/Go version the baseline was
# recorded on; allocations and allocated bytes are deterministic and are
# compared everywhere (the CI job runs --allocs on Linux).
set -euo pipefail

cd "$(dirname "$0")/.."

OUT="$(mktemp)"
trap 'rm -f "${OUT}"' EXIT

go test ./columns ./http ./sources -run '^$' -bench . -benchmem -count=1 > "${OUT}"

python3 scripts/bench_compare.py "$@" "${OUT}"
