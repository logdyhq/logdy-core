#!/usr/bin/env bash
#
# Measures backend statement coverage and fails below the threshold.
#
# example-app is a demo program and tests/ is the end-to-end suite: neither
# contains backend logic, so both are excluded from the measurement (the e2e
# suite still has to pass, it just has no statements of its own).
#
#   ./scripts/coverage.sh        # enforce 95%
#   ./scripts/coverage.sh 96     # enforce a different threshold
set -euo pipefail

cd "$(dirname "$0")/.."

THRESHOLD="${1:-95}"
PROFILE="$(mktemp)"
trap 'rm -f "${PROFILE}"' EXIT

PACKAGES=$(go list ./... | grep -v '/tests$' | grep -v '/example-app$')

go test ${PACKAGES} -coverprofile="${PROFILE}" -count=1 -timeout 300s

TOTAL=$(go tool cover -func="${PROFILE}" | tail -1 | awk '{print $3}' | tr -d '%')
echo "backend statement coverage: ${TOTAL}% (threshold ${THRESHOLD}%)"

if awk -v total="${TOTAL}" -v threshold="${THRESHOLD}" 'BEGIN { exit !(total + 0 < threshold + 0) }'; then
	echo "coverage ${TOTAL}% is below the ${THRESHOLD}% threshold" >&2
	echo "run: go tool cover -func=profile  (or go test ... -coverprofile=profile) to see the gaps" >&2
	exit 1
fi
