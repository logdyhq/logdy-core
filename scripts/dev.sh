#!/usr/bin/env bash
#
# Local development loop, driven by `make dev`.
#
# Builds what is missing or stale (UI, Go binary), writes a random log file into
# .dev/, keeps appending to it so the UI streams, and serves it with the layout
# from dev/logdy.config.json.
#
#   PORT=9000 LINES=50000 RATE=10 SPREAD=7d make dev
#
set -euo pipefail

cd "$(dirname "$0")/.."

PORT="${PORT:-8123}"
LINES="${LINES:-100000}"
# spread the generated lines over the past <SPREAD> so the timeline has history
SPREAD="${SPREAD:-60d}"
RATE="${RATE:-3}"
# 100k records are ~50 MB once buffered, more than the 32 MB default
BUFFER_SIZE="${BUFFER_SIZE:-256M}"
# keep everything, including the lines that keep streaming in
MAX_MESSAGES="${MAX_MESSAGES:-200000}"
FORMAT="${FORMAT:-json}"
DEV_DIR="${DEV_DIR:-.dev}"
CONFIG="dev/logdy.config.json"

say() { printf '\033[36m%s\033[0m\n' "$*"; }

# Rebuild only when the inputs are newer than the output.
ui_stale() {
	if [[ ! -f http/assets/index.html ]]; then
		return 0
	fi

	[[ -n "$(find ui/src ui/index.html ui/package.json -newer http/assets/index.html -type f -print -quit 2>/dev/null)" ]]
}

binary_stale() {
	if [[ ! -x bin/logdy ]]; then
		return 0
	fi

	[[ -n "$(find . -name '*.go' -not -path './ui/*' -newer bin/logdy -print -quit 2>/dev/null)" ]]
}

if [[ ! -d ui/node_modules ]]; then
	say "Installing UI dependencies"
	(cd ui && npm ci)
fi

if ui_stale; then
	say "Building the UI"
	(cd ui && npm run build)
fi

if binary_stale; then
	say "Building logdy"
	go build -o bin/logdy .
fi

say "Building the log generator"
go build -o bin/genlogs ./tools/genlogs

mkdir -p "${DEV_DIR}"
rm -f "${DEV_DIR}/app.log"

say "Writing ${LINES} lines spread over the past ${SPREAD} to ${DEV_DIR}/app.log"
./bin/genlogs -out "${DEV_DIR}/app.log" -lines "${LINES}" -format "${FORMAT}" -spread "${SPREAD}"

./bin/genlogs -out "${DEV_DIR}/app.log" -lines 0 -per-second "${RATE}" -format "${FORMAT}" &
GENERATOR_PID=$!

LOGDY_PID=""

cleanup() {
	[[ -n "${LOGDY_PID}" ]] && kill "${LOGDY_PID}" 2>/dev/null || true
	kill "${GENERATOR_PID}" 2>/dev/null || true
	wait 2>/dev/null || true
}
trap cleanup EXIT INT TERM

cat <<BANNER

  Logdy development server

    UI      http://127.0.0.1:${PORT}
    Logs    ${DEV_DIR}/app.log  (last ${SPREAD} + ${RATE} lines/sec, buffer ${BUFFER_SIZE})
    Config  ${CONFIG}   (edit the column handlers and reload the page)
    Queries level == "error"  ·  status >= 500  ·  duration_ms > 400
    API     curl 'http://127.0.0.1:${PORT}/api/v1/records?after_seq=50000&limit=2'

  Press Ctrl-C to stop.

BANNER

./bin/logdy follow "${DEV_DIR}/app.log" --config "${CONFIG}" --port "${PORT}" \
	--buffer-size "${BUFFER_SIZE}" --max-message-count "${MAX_MESSAGES}" \
	--no-analytics --no-updates --full-read &
LOGDY_PID=$!

wait "${LOGDY_PID}"
