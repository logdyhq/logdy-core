# Buffers, memory and operations

## The buffer and its limits

Records live in a bounded ring buffer. Two limits apply:

- `--max-message-count` — records kept (default 1000000).
- `--buffer-size` — bytes kept (default 256 MiB).

When a limit is hit the oldest records are evicted (`dropped_total` in
`GET /api/v1/meta` counts them). `POST /api/v1/buffer {"records":n,"bytes":n}`
changes the limits at runtime (0 keeps the current value; lowering trims
immediately). The UI's Sources panel and the stats line show
`now of limit` and the dropped count.
`POST /api/v1/buffer/reset` empties the buffer and detaches every source —
the Sources panel's red "Reset buffer".

### Per-source share

When the buffer is full, the source that filled it rotates its **own** oldest
records instead of evicting other sources' records: `--max-source-share`
(default 0.5) is the share of the buffer one source may occupy before it starts
evicting itself. Records without a source label (piped stdin) are not capped.
`--source-max-lines` and `--source-max-age` are optional per-source caps
(0 = unlimited).

## The content store

Record bodies are kept in a content store on disk (`--content-dir`, default
`logdy-content/` in the working directory); buffered rows stay small and carry
a reference. Tailed files are referenced in place (they must still exist for the
body to be readable; a missing file falls back gracefully). The directory is
created `0700` and segments are written `0600`: buffered log bodies are not
readable by other local users. Size the disk for the bodies you retain, and
delete/relocate the directory when the buffer's content is no longer needed.
If the store cannot be opened, the process falls back to in-memory bodies.

## The reaper

`--source-reaper` (default **on**) clears the buffer after a period without a
data read — 10 minutes by default (`--source-reaper-idle`):

- **Resets the countdown**: reads of records, facets, histogram, signatures;
  source attach/detach.
- **Does not reset**: the metadata (`/api/v1/meta`, `/api/status`) poll, the
  scan-status poll.
- **Holds it off**: an in-progress source backfill. Attached sources keep
  following after a clear; the next record starts a fresh window.
- `--source-reaper=false` disables it. `--source-reaper-idle 0` means the
  10-minute default, **not** disabled.

## Stats and health

`GET /api/v1/meta` reports `records`, `bytes`, the limits, `dropped_total`,
`first_seq`/`last_seq`/`next_seq`, `ts_sorted`, `rss_bytes` and `mem` (heap,
GC slack, stack, runtime) — the numbers the UI's stats line shows. The Web UI
shows record/byte usage, the dropped note, and the Sources panel's load
progress. `/api/v1/scan-status` reports the heavy-scan progress.

## Flags to know

- Buffer: `--max-message-count`, `--buffer-size`, `--max-source-share`,
  `--source-max-lines`, `--source-max-age`, `--content-dir`, `--gogc`.
- Reaper: `--source-reaper`, `--source-reaper-idle`.
- Exposure: `--ui-ip` (default `127.0.0.1`), `--ui-pass`, `--api-key`,
  `--pprof` (off by default; pprof listens on `127.0.0.1:6060`).
- `--ui-title`, `--no-analytics`, `--no-updates`.

## Security posture

- **Never expose the UI without `--ui-pass`.** A non-loopback bind without a
  password is refused at startup. The browser UI cannot read rows without the
  password (the read API only accepts the API key or the UI password, and the
  browser cannot send the API key). The Docker image reads `LOGDY_UI_PASS`;
  the systemd unit reads `/etc/logdy/logdy.env`.
- The UI password travels in the request URL (the read API and WebSocket take
  it as `?password=`), so terminate TLS at a reverse proxy when the network is
  not trusted; the proxy's access logs will contain the password unless URL
  logging is disabled. "Remember password" is opt-in (localStorage);
  `allowHtmlInText` on a column is an explicit opt-in because the cell's HTML
  renders in the UI's origin.
- The read API's auth rules and the WebSocket's are in [read-api](read-api.md)
  and [websocket](websocket.md). The Host allow-list refuses a DNS-rebinding
  `Host`; a reverse proxy must listen on localhost, forward an IP Host or have
  its name in `--cors-origin`.
- `--api-key` protects the read API; it does not protect the WebSocket or
  `/api/v1/buffer` (UI password only). The sources/docker APIs are guarded by
  the UI password.
- pprof is opt-in (`--pprof`): heap/goroutine dumps can contain logs and
  secrets.
- `q` is capped at 4 KiB; bodies are size-capped; the HTTP/OTLP servers have
  read/idle timeouts; the sources attach accepts only detection-listed items;
  the layout save requires the UI password and same-origin.

## Performance

The recorded figures, the benchmarks and the allocation gates are in
[performance](performance.md). `make bench` compares against the committed
baseline; the `TestPerf…` budgets fail the normal test run on a regression.
