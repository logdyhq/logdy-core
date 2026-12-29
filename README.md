# Logdy - terminal logs in web browser

<p align="center">
<img src="https://github.com/logdyhq/logdy-core/assets/1653294/9ec8cb3f-0b8f-4523-b600-377444734b9d" height=100/>
</p>

<p align="center">
<strong> <a href="https://logdy.dev">Webpage</a> | 
<a href="https://demo.logdy.dev">Demo</a> | 
<a href="https://logdy.dev/docs/quick-start">Docs</a> | 
<a href="https://github.com/logdyhq/logdy-core/releases">Download</a> | 
<a href="https://logdy.dev/blog">Blog</a> | </strong> 
<a href="https://github.com/logdyhq/logdy-core/actions/workflows/test.yml">
  <img src="https://github.com/logdyhq/logdy-core/actions/workflows/test.yml/badge.svg"/>
</a>
</p>

### Latest version: 0.23.1 (27 December 2026) - [Release notes](https://github.com/logdyhq/logdy-core/releases/tag/v0.23.1)

Logdy is a lightweight, single-binary log viewer that works just like `grep`, `awk`, `sed`, or `jq`. Simply add it to your PATH—no installation, deployment, or compilation required. It runs entirely locally, ensuring security and privacy. [Read more](https://logdy.dev/docs/what-is-logdy).

### Key features
* Zero-dependency single binary
* Embedded Web UI
* Real-time log viewing and filtering
* Secure local operation
* Multiple input modes (files, stdin, sockets, REST API, Docker containers)
* Custom parsers and columns with TypeScript support (code editor with types support)
* Go library integration
* An in-UI copilot: an OpenAI-compatible model that reads the buffer and changes the view
* Cross-build support for Raspberry Pi (ARMv6/ARMv7/ARM64)

### Standalone use
```bash
# Use with any shell command
$ tail -f file.log | logdy
WebUI started, visit http://localhost:8080

# Read log files
$ logdy follow app-out.log --full-read
WebUI started, visit http://localhost:8080

# Read the logs of docker containers, picked from a list
$ logdy docker
WebUI started, visit http://localhost:8080

# Run as a service that detects docker, pm2, nginx, apache, mongodb, custom files
$ logdy service
Detected log sources:
  • nginx        (readable)   nginx access logs (combined format, paths from the running config)
      /var/log/nginx/access.log
  ...
WebUI started, visit http://localhost:8080
```
More use [modes in the docs.](https://logdy.dev/docs/explanation/command-modes)

### Running as a service (native log sources)
`logdy service` runs Logdy as a long-lived log service. On startup it **detects
the log sources present on the host** — docker, systemd-journald, pm2, nginx,
apache, mongodb, kubernetes node logs, rsyslog, and more — reports what it
found (including sources that are present but *not readable*, with the group or
permission to fix), and streams the attached ones into the web UI. Piping into
Logdy keeps working unchanged.

```bash
$ logdy service                       # detect everything, attach from the web UI
$ logdy service --auto                # detect and attach every readable source
$ logdy service --attach nginx,pm2    # attach specific sources at startup
$ logdy service --detect-only         # print the detection report and exit
$ logdy service /var/log/app.log      # a custom location: offered as the `files` source
$ logdy service "/opt/logs/*.log" /srv  # a glob and a directory (every file directly inside)
```

Files, globs and directories given as arguments are offered as the **`files`**
source — a custom log location none of the built-ins knows about. It shows up in
the Sources panel with its sizes, and loads through the same columns wizard as
any other source; `--attach files` loads it at startup. A directory means every
file directly inside it (not recursive); JSON lines carry their fields, anything
else is kept as text.

The web UI has a **sources panel** (next to the containers picker) that lists
the detection report — readable / not readable / not present, with the
permission hint and candidate paths — and attaches or detaches sources while
Logdy runs.

To see it populated without installing anything, `make sources-demo` builds a
container with a running nginx, pm2-style app logs, a mongodb-style JSON log,
rsyslog-style auth lines and a custom app log (via its own descriptor in
`/etc/logdy/sources.d/`), all attached at startup — then open
`http://localhost:8123` (the password is `demo`; the container binds
`0.0.0.0`, which is exactly where the UI password unlocks the read API).

Sources are described by small YAML descriptors (detect probes, path
resolution, read mode, line parsing, labels). The built-in set ships in the
binary; drop your own in `/etc/logdy/sources.d/` (or `--sources <dir>`) to add
custom files or override a built-in — same `source` name wins:

```yaml
# /etc/logdy/sources.d/myapp.yaml
source: myapp
description: my app's log file
detect:
  - file: /srv/myapp/app.log
read:
  type: tail
  paths: ["/srv/myapp/app.log"]
parse:
  type: regex
  pattern: '^(?P<ts>\S+) (?P<level>\w+) (?P<message>.*)$'
  ts_field: ts
map:
  source: myapp
  service: myapp
  level: "{level}"
```

Every record is labelled with `source`, `service`, `unit` and `level`
(`origin.source == "nginx"` in the query bar), so a mixed buffer stays
filterable and facets work per source. The tail engine follows log rotation
(logrotate rename+create and copytruncate) and in-place truncation (pm2
truncates its logs on flush); journald is read via `journalctl -o json -f`.

**Nothing you load is silently truncated**: the picker shows each file's size
and creation/modification dates so the choice is informed, and what you pick
loads whole. What does bound the buffer is its own size (`--max-message-count`,
`--buffer-size`) plus `--max-source-share` (default 0.5): when the buffer is
full, the fullest source rotates its own oldest records instead of everyone
else's. For very chatty setups, `--source-max-lines` and `--source-max-age`
are available as opt-in caps (both 0 = unlimited). An unattended instance
does not hold its window forever: the **reaper** (on by default) clears the
buffer after 10 minutes without a data read — records, facets, faceted
counts — while the attached sources keep following, so what arrives next
fills the buffer again. Reads of the records/facets/histogram/signatures
restart the countdown and attaching a source counts as use; a source backfill
in progress is never cleared under. `--source-reaper=false` turns it off,
`--source-reaper-idle` changes the 10m window. Records whose timestamp is
clearly misparsed (kernel uptime seconds landing in 1970) are restamped with
their arrival time — a correction, not a limit. Messages without a source
label (piped stdin) are never capped.

**Stopping a source removes its lines from the buffer** — detaching says
"this source's records are gone", and the count of removed records comes back
with the detach response.

### Reading Docker containers
`logdy docker` reads the container list straight from the Docker daemon, asks
which containers to follow and streams their logs into the same in-memory buffer
as every other input, so you can search, filter and inspect them in the web UI.

```bash
# pick containers from a list in the terminal
$ logdy docker

# or name them, no prompt
$ logdy docker api db

# the whole history instead of the last 1000 lines, then keep following
$ logdy docker api --tail all

# load what the containers have already logged and stop (snapshot mode)
$ logdy docker api --no-follow

# stopped containers are listed too
$ logdy docker --all
```

Containers can also be picked in the browser: start `logdy docker` without
arguments and leave the terminal prompt empty, then use the Docker button in the
web UI. Streams can be started and stopped there while Logdy is running, and
stopping one keeps the lines already loaded.

| flag | meaning |
| --- | --- |
| `--host` | daemon address; defaults to `DOCKER_HOST`, then `unix:///var/run/docker.sock` |
| `--tail` | historical lines per container (default 1000, `all` for the whole history) |
| `--since` | only what is newer than this: `30m`, `2h`, `7d`, `1d12h`, or a timestamp (`2026-12-10T10:00:00Z`) |
| `--no-follow` | load what is there and stop, instead of following new lines |
| `--all` | list containers that are not running too |

Plain `unix://` and `tcp://` daemons are supported (including a remote
`DOCKER_HOST`); TLS and ssh daemons are not yet. `--since` is converted for you:
the daemon's log API only parses Unix seconds, so a duration or an RFC 3339
timestamp typed at the flag (as `docker logs` accepts them) becomes one before the
request is sent. Every line keeps the timestamp
the container wrote it with, so the chart and the time filters work on container
logs exactly as they do on files.

`logdy docker` brings its own layout, so the table opens with **Time ·
Container · Stream · Message** and two facets (*Container* and *Stream*) instead
of one opaque column of raw JSON. It is only a default: a `logdy.config.json`
saved from the UI replaces it, and the saved file keeps winning on the next start.

Which container a line came from is part of the record and of the query language,
so two followed containers can be told apart:

```bash
logdy docker api db
# then in the search bar, or in a read-API call:
#   origin.container == "api"
#   origin.container_id == "3f5c1a9…"   (the id survives a rename)
#   origin.container == "api" and origin.container != "" and data.level == "error"
```

The picker in the browser does the same thing in one click: selecting a facet
value adds `origin.container == "…"` to the query.

> Logdy talks to the Docker API, which is root-equivalent on the host. The
> container picker is only enabled by the `docker` command, never by the other
> modes, and it is protected by `--ui-pass` when that is set.

**Lifecycle events** stream alongside the logs by default (`--events`, on):
`die`, `oom`, `kill`, `restart`, `start/stop` and `health_status` become JSON
records labelled `source: docker` with a level (`die` with a non-zero exit,
`oom` and `unhealthy` are errors), so the buffer tells you a container was
OOM-killed before its log stream just ends. `--events=false` turns it off.

**Resource stats** are opt-in (`--stats`): attached containers produce one
JSON record per 5 seconds (`cpu_percent`, `mem_usage`/`mem_percent`,
`net_rx`/`net_tx`, `block_read`/`block_write`, `pids`), throttled because the
buffer is for logs, not a metrics database.

**Push inputs** (`logdy service --attach syslog` / `--attach otlp`) accept
logs from elsewhere: a syslog receiver on UDP+TCP (RFC 5424 / RFC 3164,
default port 5514) for appliances and network devices, and an OTLP/HTTP logs
receiver on port 4318 that takes both protobuf (the OpenTelemetry Collector's
default encoding) and JSON — the highest-leverage protocol, since a collector
in front can fan *everything* into Logdy.

### Use as a Go library
```go
package main

import "github.com/logdyhq/logdy-core/logdy"

func main(){
  logdyLogger := logdy.InitializeLogdy(logdy.Config{
    ServerIp:       "127.0.0.1",
    ServerPort:     "8080",
  }, nil)

  // app code...

  logdyLogger.LogString("This is a message")
  logdyLogger.Log(logdy.Fields{"msg": "supports structured logs too", "url": "some url here"})
}
```
Check [docs](https://logdy.dev/docs/golang-logs-viewer) or [example app](https://github.com/logdyhq/logdy-core/blob/main/example-app/main.go).

## Demo of the UI
Visit [demo.logdy.dev](https://demo.logdy.dev)


![autogenerate](https://github.com/logdyhq/logdy-core/assets/1653294/bfe09fa8-bbba-46fa-b54d-503f796c7b57)

Visit [logdy.dev](http://logdy.dev) for more info and detailed documentation.

##### Project status: New features added actively.

Logdy is in active development, with new features being added regularly. Feedback is welcome from early adopters. Feel free to post [Issues](https://github.com/logdyhq/logdy-core/issues), [Pull Requests](https://github.com/logdyhq/logdy-core/pulls) and contribute in the [Discussions](https://github.com/logdyhq/logdy-core/discussions). Stay tuned for updates, visit [Logdy Blog](https://logdy.dev/blog).

## Install using script
The command below will download the latest release and add the executable to your system's PATH. You can also use it to update Logdy.

```bash
curl https://logdy.dev/install.sh | sh
```

## Install with Homebrew (MacOS)
On MacOS you can use homebrew to install Logdy.

```bash
brew install logdy
```

## Download precompiled binary

Navigate to [releases](https://github.com/logdyhq/logdy-core/releases) Github page and download the latest release for your architecture.

```bash
wget https://github.com/logdyhq/logdy-core/releases/download/vX.Y.Z/logdy_linux_arm64;
mv logdy_linux_arm64 logdy;
chmod +x logdy;
```
Additionally, you can [add the binary to your PATH](https://logdy.dev/docs/how-tos#how-to-add-logdy-to-path) for easier access.

## Raspberry Pi

`logdy` runs well on Raspberry Pi with 32-bit and 64-bit OS images.

### Build Raspberry Pi binaries
Use the dedicated script to generate binaries for:
- `linux/armv6` (Pi Zero / Pi 1)
- `linux/armv7` (Pi 2 / Pi 3 with 32-bit OS)
- `linux/arm64` (Pi 3/4/5 with 64-bit OS)

```bash
./scripts/build_rpi.sh X.Y.Z
```

Generated files:
- `bin/logdy_linux_armv6`
- `bin/logdy_linux_armv7`
- `bin/logdy_linux_arm64`

### Install as a service on Raspberry Pi (systemd)
This repository includes a hardened service unit at `packaging/systemd/logdy.service`.

Example installation flow on Raspberry Pi:
```bash
sudo install -m 0755 ./bin/logdy_linux_arm64 /usr/local/bin/logdy
sudo ./scripts/install_rpi_service.sh /usr/local/bin/logdy
```

By default, service mode starts:
- `logdy --ui-ip 0.0.0.0 --ui-pass="$LOGDY_UI_PASS" --port 8080 service`

The unit takes the password from `/etc/logdy/logdy.env` (generated and printed
by the installer). A non-loopback bind without `--ui-pass` is refused at
startup.

which detects the host's log sources (docker, journald, pm2, nginx, apache,
mongodb, …) and attaches them from the web UI. The install script adds the
service user to the `docker`, `systemd-journal` and `adm` groups when they
exist, so the sources are actually readable — detection reports any source it
can see but not read.

Then access the UI from your network:
- `http://<raspberry-pi-ip>:8080`
## Quick start
Whatever the below command will produce to the output, will be forwarded to a Web UI.
```bash
node index.js | logdy
```
The following should appear
```
INFO[2024-02...] WebUI started, visit http://localhost:8080    port=8080
```
Open the URL Address and start building parsers, columns and filters.

There are multiple other ways you can run Logdy, check the [docs](https://logdy.dev/docs/explanation/command-modes).

## Install Go library
```bash
go get -u github.com/logdyhq/logdy-core/logdy
```
[Read more](https://logdy.dev/docs/golang-logs-viewer) about how to use Logdy embedded into your Go app.

## Documentation

For product documentation navigate to the [official docs](https://logdy.dev/docs/quick-start).

## CLI Usage

```bash
Usage:
  logdy [command] [flags]
  logdy [command]

Available Commands:
  completion  Generate the autocompletion script for the specified shell
  demo        Starts a demo mode, random logs will be produced, the [number] defines a number of messages produced per second
  docker      Reads logs from Docker containers. Without arguments it lists the containers and asks which ones to follow. Example `logdy docker api db`
  follow      Follows lines added to files. Example `logdy follow foo.log /var/log/bar.log`
  forward     Forwards the STDIN to a specified port, example `tail -f file.log | logdy forward 8123`
  help        Help about any command
  service     Runs Logdy as a log service: detects local log sources (docker, pm2, nginx, apache, mongodb, custom files) and streams the attached ones into the web UI
  socket      Sets up a port to listen on for incoming log messages. Example `logdy socket 8233`. You can setup multiple ports `logdy socket 8123 8124 8125`
  stdin       Listens to STDOUT/STDERR of a provided command. Example `logdy stdin "npm run dev"`
  utils       A set of utility commands that help working with large files

Flags:
      --api-key string                API key (send as a header Authorization) (env: LOGDY_API_KEY)
      --append-to-file string         Path to a file where message logs will be appended, the file will be created if it doesn't exist (env: LOGDY_APPEND_TO_FILE)
      --append-to-file-raw            When 'append-to-file' is set, raw lines without metadata will be saved to a file
      --bulk-window int               A time window during which log messages are gathered and send in a bulk to a client. Decreasing this window will improve the 'real-time' feeling of messages presented on the screen but could decrease UI performance (default 100)
      --buffer-size string            Max amount of memory used by the message buffer, in bytes or with a K/M/G suffix (env: LOGDY_BUFFER_SIZE) (default "32M")
      --config string                 Path to a file where a config (json) for the UI is located (env: LOGDY_CONFIG)
      --cors-origin string            Comma-separated origins (scheme://host[:port]) whose browser pages may call the API and the WebSocket, e.g. https://app.example (env: LOGDY_CORS_ORIGIN)
      --disable-ansi-code-stripping   Use this flag to disable Logdy from stripping ANSI sequence codes
  -t, --fallthrough                   Will fallthrough all of the stdin received to the terminal as is (will display incoming messages)
  -h, --help                          help for logdy
      --max-message-count int         Max number of messages that will be stored in a buffer for further retrieval. On buffer overflow, oldest messages will be removed. (default 1000000)
      --max-source-share string       How much of the message buffer a single source may hold (0-1] before it starts rotating its own tail instead of evicting other sources' records (env: LOGDY_MAX_SOURCE_SHARE) (default "0.5")
      --source-max-age string         Optional age limit for loading a source's lines, e.g. 30d or 720h (0 = unlimited) (env: LOGDY_SOURCE_MAX_AGE) (default "0")
      --source-max-lines string       Optional cap on how many lines a single source keeps in the buffer (0 = unlimited) (env: LOGDY_SOURCE_MAX_LINES) (default "0")
      --source-reaper                 Clear the message buffer after a period without any data read; attached sources keep following (default on)
      --source-reaper-idle string     How long the buffer waits without a data read before the reaper clears it (env: LOGDY_SOURCE_REAPER_IDLE) (default "10m")
  -n, --no-analytics                  Opt-out from sending anonymous analytical data that helps improve Logdy
  -u, --no-updates                    Opt-out from checking updates on program startup
  -p, --port string                   Port on which the Web UI will be served (env: LOGDY_PORT) (default "8080")
      --rotate-file-size string       If set, how big the file can grow before being rotated, used K/M/G to describe the size, example: 15M -> 15 megabytes (env: LOGDY_ROTATE_FILE_SIZE)
      --ui-ip string                  Bind Web UI server to a specific IP address (env: LOGDY_UI_IP) (default "127.0.0.1")
      --ui-pass string                Password that will be used to authenticate in the UI (env: LOGDY_UI_PASS)
      --ui-path string                Serve the Web UI under a subpath, for example /logdy (env: LOGDY_UI_PATH)
  -v, --verbose                       Verbose logs
      --version                       version for logdy
```

**It is possible to also provide some of the options as ENV variables, read more in the docs**

## HTTP API

### Insert logs
`POST /api/log` accepts a batch of messages. Requires `--api-key` to be set; send it as `Authorization: Bearer <key>`.

```bash
curl -X POST http://localhost:8080/api/log \
  -H "Authorization: Bearer my-key" \
  -H "Content-Type: application/json" \
  -d '{"source":"my-app","logs":[{"ts":"2026-12-08T19:00:00Z","log":"hello"}]}'
```

`ts` accepts either an RFC 3339 timestamp or a UNIX timestamp in milliseconds; `log` can be any JSON value.

### Download buffered logs
`GET /api/log/download` exports what the server currently holds in its message buffer (`--max-message-count`, `--buffer-size`).

Every message carries a monotonic `seq` that, unlike the timestamp `id`, never repeats. A reader that keeps the last `seq` it saw can tell exactly how many messages it missed when they fall out of the buffer.

| Query parameter | Description |
| --- | --- |
| `format` | `jsonl` (default, one JSON message per line) or `csv` |
| `limit` | export only the `N` most recent messages (default: all) |
| `password` | UI password, required when `--ui-pass` is set (an `Authorization: Bearer <password>` header also works) |

```bash
curl -OJ "http://localhost:8080/api/log/download?format=csv"
```

When the UI is served under a subpath, the endpoint follows it (`--ui-path /logdy` → `/logdy/api/log/download`).

### Docker containers

Available when Logdy runs in docker mode (`logdy docker`); in every other mode
they answer `503`. The UI password is required as `?password=` when `--ui-pass`
is set (a `Authorization: Bearer <password>` header works too).

| Endpoint | Description |
| --- | --- |
| `GET api/docker/containers?all=1` | containers the daemon knows plus the streams Logdy follows |
| `POST api/docker/attach` | start streaming `{"containers":["api"],"tail":1000,"follow":true}` |
| `POST api/docker/detach` | stop streaming one container `{"container":"api"}` |

```bash
curl -X POST http://localhost:8080/api/docker/attach \
  -H "Content-Type: application/json" \
  -d '{"containers":["api","db"],"tail":500,"follow":true}'
```

`tail` is the number of historical lines (`-1` for the whole history, `0` for
new lines only). Attaching an unknown container does not fail the request: the
answer lists what started in `attached` and why the rest failed in `failed`.

### Native log sources

Available when Logdy runs in service mode (`logdy service`); in every other
mode they answer `503`. The UI password is required as `?password=` when
`--ui-pass` is set (a `Authorization: Bearer <password>` header works too).

| Endpoint | Description |
| --- | --- |
| `GET api/sources` | detected sources on this host plus the currently attached ones |
| `POST api/sources/attach` | start reading `{"sources":["nginx","pm2"]}` |
| `POST api/sources/detach` | stop reading one source `{"source":"nginx"}` |

```bash
curl -X POST http://localhost:8080/api/sources/attach \
  -H "Content-Type: application/json" \
  -d '{"sources":["nginx","pm2"]}'
```

Detection reports permission problems explicitly (`found but not readable —
check file permissions or group membership`), so a host where `/var/log/nginx`
is `0640 root:adm` tells you what to fix instead of silently finding nothing.
Attaching an unknown or already-attached source does not fail the request: the
answer reports the outcome per source.

### Read API for agents

`/api/v1/meta` and `/api/v1/records` are the read side of the buffer, made for
programmatic readers (an agent, a script, an editor plugin): no browser, no
`logdy-client-id`, bounded responses.

The API documents itself: `GET /api/openapi.json` (or `?format=yaml`) is an
OpenAPI 3.0.3 document of every operation — the read API, the buffer, the
sources panel, the docker picker, the layout save, the export, the ingest, the
bootstrap status and the UI links — with the response schemas reflected from
the Go types the handlers encode. The same operations are MCP tools:
`logdy mcp --url http://127.0.0.1:8080` is a stdio MCP server over a running
instance, and `POST /mcp` serves the same tools over streamable HTTP (both take
the API key or the UI password). An agent that found a record can hand a person
the link to it: `GET /api/v1/ui-link?q=...&record=<seq>` opens the UI on that
query, window and record. Details: [docs/agents.md](docs/agents.md).

Authentication: with `--api-key` set, send `Authorization: Bearer <key>`. Without
a key the API is only served when Logdy is bound to loopback (`--ui-ip
127.0.0.1`, the default); bound anywhere else it answers `403` until you set a
key. This keeps `node app.js | logdy` usable without handing the buffer to the
network.

The UI password works here too: `?password=<ui password>` or `Authorization:
Bearer <ui password>` unlocks the read API, which is what the browser UI uses.
The precedence is: UI password, then the API key (when `--api-key` is set a
missing key answers `401`, even on loopback), then the loopback-only rule
(`403` otherwise). `/api/v1/buffer` and the WebSocket are guarded by the UI
password only — the API key is not accepted there. When the UI is bound off
loopback, set `--ui-pass`: the browser can send the password, never the API
key, and without a password the UI shows no rows.

`GET /api/v1/meta` describes what the buffer still holds:

```json
{"generation":"kQvB7xJc1mZp","first_seq":151,"last_seq":200,"next_seq":201,
 "records":50,"bytes":5234,"records_limit":100000,"bytes_limit":33554432,
 "dropped_total":150,"engine":"github.com/logdyhq/breser v0.1.0"}
```

`GET /api/v1/records` returns a bounded page, oldest first unless `order=desc`
(the UI always sends `order=desc`):

| query parameter | meaning |
| --- | --- |
| `limit` | records to return (default 50, max 500) |
| `bytes` | payload budget for the page (default 256 KiB, max 1 MiB) |
| `scan` | records to examine at most: a positive cap, or the literal `all` (the whole window; progress via `/api/v1/scan-status`). Default 20000. A facet selection with `scan=all` stops once the page is full; add `facets=1` to count over the whole window |
| `facet` | repeatable `Name:value` selection; values of one name are OR, different names AND. Applied against the facet index — no body |
| `facets` | `facets=1` also returns the facet counts over the examined window |
| `columns` | `columns=0` skips the layout column rendering |
| `order` | `desc` for newest first (default `asc`) |
| `before_seq` | page backwards: the newest matches with a seq below this |
| `q` | a [Breser](https://logdy.dev/docs/breser) query over `{data, raw, ts, origin}` |
| `from` / `to` | timestamps in ms that bound the *scan*, not just the result (see below) |
| `after_seq` | continue after a seq number |
| `cursor` | continue after a seq, bound to the process generation |
| `around_seq` + `before`/`after` | context around one record |

`from` and `to` exist because a timeframe alone only filters: the buffer is
ordered by sequence number, so a query with `ts >= …` still walks the whole scan
budget. When the buffered timestamps are non-decreasing (the normal case) the
read binary-searches the buffer and examines only the records inside the window —
an order of magnitude less work on a narrow selection. A backdated or replayed
feed clears that property and reads fall back to the full walk; the query still
decides which records are returned either way, so `from`/`to` can only make a
read cheaper, never change its answer.

```bash
# the same question, but only the records in this hour are examined
curl "http://localhost:8080/api/v1/records?q=level == \"error\"&from=1793366400000&to=1793370000000"
```

Every response carries `first_seq` and `last_seq` (the retained window),
`dropped` (how many records were evicted between your cursor and the oldest one
still available), `scanned`, `returned`, `truncated` and `next_cursor`, plus
`elapsed_ms` — what the read cost, in milliseconds, which is also what the UI's
"scanned N in M ms" line shows. A cursor
from a previous process is refused with `409 {"error":"process restarted"}`
instead of silently resuming at the wrong place. `next_after_seq` advances over
records that were *scanned*, including ones the query filtered out, so a page
that matches nothing still makes progress.

```bash
curl "http://localhost:8080/api/v1/records?q=data.level == \"error\"&limit=20"
curl "http://localhost:8080/api/v1/records?around_seq=120&before=5&after=5"
```

When the UI layout defines columns (`logdy.config.json`, the file the UI saves),
the column handlers are compiled and run in the Logdy process, and every record
carries a `columns` object keyed by column id, using the same cell shape the UI
renders (`text`, `isJson`, `style`, `facets`, `error`). `GET /api/v1/meta` lists
them under `columns`, and `columns=0` turns them off for a caller that only wants
raw records. A handler that throws becomes an `error` cell; it does not fail the
page.

This means the TypeScript columns an agent sees through the API are the same ones
a human sees in the browser: one implementation, not two.

### The copilot

The Web UI's copilot is a chat in the right-hand rail (and in full screen) that
reads the buffer through the same operations the read API and the MCP server
expose, and changes the table's view on request. It speaks any
**OpenAI-compatible** chat-completions endpoint; the instances stay on the
server:

```bash
logdy follow app.log --ai-instances '[
  {"name":"OpenAI","baseURL":"https://api.openai.com/v1","model":"gpt-4o","apiKey":"sk-…"},
  {"name":"Local","baseURL":"http://127.0.0.1:11434/v1","model":"qwen2.5:14b"}
]'
```

The picker in the copilot header chooses an instance (the browser receives only
names and models), the one in the composer chooses the access — **Full access**
(everything the user can; destructive operations still ask) or **Read-only**
(reads and view changes only). The model's tools are the operations table's MCP
tools plus `ui_view` (query, window, order, facets, a record's drawer); a
destructive call pauses the turn with a confirm card, and every view change is
shown in the chat with an Undo. Widgets (records, histogram, signatures, facets,
sources, link) are live views of a query, rendered by the UI from the read API.

The copilot is stateless on the server: the browser holds the transcript
(sessions survive a reload) and sends it with each turn to `POST api/ai/chat`,
which streams typed SSE frames. The contract — the transcript, the events, the
permission rules, the widget catalog — is in [docs/copilot.md](docs/copilot.md).

### Layout and columns

The UI saves its layout to `logdy.config.json` in the working directory (or the
file `--config` names). The server compiles it, applies it to every record, and
reloads when the file changes. A column either declares its extraction — no
JavaScript:

```json
{"id": "level", "name": "Level", "from": "level", "type": "string", "faceted": true}
{"id": "ms", "name": "Duration", "from": "context.ms", "type": "number"}
{"id": "when", "name": "When", "from": "when", "type": "timestamp", "dateFormat": "2006-01-02 15:04:05"}
{"id": "ok", "name": "OK", "from": "flags.ok", "type": "bool"}
```

- `from` is a dotted path into the record's JSON payload (not the query
  envelope). `type` is `string` (the default), `number`, `bool` or `timestamp`.
  A timestamp renders as `YYYY-MM-DD HH:MM:SS` in the value's own offset;
  `dateFormat` pins a Go time layout, and without one (or with `"auto"`) the
  common shapes — RFC 3339 with its colon offset, `2006-01-02 15:04:05` with
  or without fraction, CLF and syslog — are detected. A value
  that does not parse becomes an `error` cell and never fails the page; a
  missing path is an empty cell.
- `faceted: true` indexes the column at ingest. `GET /api/v1/facets` counts it
  over the whole buffer; `facet=<name>:<value>` selects it on the records, the
  facets and the histogram (the facet name is the column's `name`).
- A column with `from` never pays for JavaScript. `handlerTsCode` stays the
  escape hatch — the handler runs in the goja sandbox with a 100 ms per-record
  timeout and a throw becomes an `error` cell. `parser.tsCode` turns a
  plain-text line into fields (the timestamp it returns stamps the record) for
  layouts that read non-JSON input; `settings.middlewares` transform the record
  before it is buffered.
- A layout that does not compile is reported as `columns_error` on
  `GET /api/v1/meta` and left out until it does; `meta` lists the compiled
  columns, `columns=0` skips the rendering.
- `settings.entriesOrder` is the table's display order: `"asc"` (the default)
  puts the oldest record on top and the newest at the bottom, the way a log
  tail reads; `"desc"` puts the newest on top. The buffer is still read
  newest-first — the order is presentation only. Scrolling against the oldest
  edge of the loaded window pulls the previous page in above the rows and
  keeps the rows on screen where they are, and new records arriving while
  following refresh the newest page without moving what you are reading (at
  the newest edge the new records are what you see).

### Facets

`GET /api/v1/facets` counts the values of every faceted column for a query. The
counts describe the **buffer**, not a page: a reader that scrolls to older
records must not see the sidebar numbers move under it.

| query parameter | meaning |
| --- | --- |
| `q` | a Breser query; the same one `/records` takes |
| `facet` | repeatable `Name:value` selection, narrowing the counts exactly as it narrows records |
| `from` / `to` | timestamps in ms bounding the scan |
| `scan` | records to examine at most |

```json
{"generation":"…","facets":{"Level":[{"value":"error","count":2828},{"value":"info","count":7209}]},
 "facet_records":2828,"scanned":2828,"elapsed_ms":6.2}
```

`facet_records` is how many records matched; `scanned` is how many were examined
— they differ when a timeframe leaves most of the buffer outside the window.

A selection (`?facet=Name:value`) is matched against the indexed facet values,
never the body. Values of one name are OR, different names AND, and a group
keeps its sibling values of its own name: selecting `level=error` still lists
`info` and its count (the self-excluding count). The same selection filters
`/api/v1/records` and `/api/v1/histogram`.

The synthetic facet `origins` splits records by where they came from:
`origin_source_<source>` (with `|<file base>` for file tails),
`origin_container_<name>`, `origin_file_<name>`, `origin_port_<port>`, or
`origin_na`. It is selectable like any facet, and `group=origins` splits the
chart by it.

### Histogram

`GET /api/v1/histogram` buckets the matching records over time: the data behind
the chart.

| query parameter | meaning |
| --- | --- |
| `buckets` | how many bars (default 60, max 500) |
| `from` / `to` | the charted window in ms; it also bounds the scan |
| `q` | only count records matching this query |
| `facet` | repeatable `Name:value` selection |
| `group` | split every bucket by one facet's values, for stacked bars |
| `scan` | records to examine at most |

```json
{"first_ts":1793366400000,"last_ts":1793370000000,"bucket_ms":60000,
 "counts":[12,40,8],"matched":60,"scanned":60,
 "group":"Method",
 "groups":[{"value":"GET","total":35,"counts":[7,22,6]},
           {"value":"POST","total":25,"counts":[5,18,2]}]}
```

`groups` is present only with `group=`, ordered biggest first and capped at 12
series: a record without the facet counts as `(none)`, a record carrying several
values of it counts once per value (so a stack can add up to more than `counts`),
and the tail folds into `(other)`. The bars keep the bucket counts they always
had; `groups` is the same data split, not an extra scan.

### Fingerprints

`GET /api/v1/signatures` groups the records in a window by their normalized
shape: same message, different ids, numbers, addresses and paths. It answers
"what is failing, and how often" without handing a model thousands of lines.

```json
{"generation":"…","first_seq":1,"last_seq":60,"window":{"from_seq":1,"to_seq":60,"scanned":60},
 "signatures":[{"hash":"485051f5464ffbc2","pattern":"db connection refused <ip>","level":"error",
                "source":"stdio","count":40,"first_seq":1,"last_seq":40,
                "sample_seq":1,"sample":{"seq":1,"ts":1700000000001,"content":"…"}}]}
```

| query parameter | meaning |
| --- | --- |
| `limit` | signatures to return (default 20, max 100) |
| `scan` | records to examine (default 20000); the window is reported |
| `context` | neighbours to attach to each sample (default 0, max 5) |
| `q` | only group records matching a [Breser](https://logdy.dev/docs/breser) query |
| `after_seq` / `cursor` | start the window after a seq, same semantics as `/records` |

Normalization masks UUIDs, IP addresses, hex ids, floats, integers, quoted
strings and absolute paths; paths and IPs are masked before numbers, otherwise
`/api/items/1` and `10.4.51.7` would fragment into per-request and per-host
signatures. Counts are exact **for the scanned window**, which is in the
response — there are no lifetime counts and no claim about what fell out of the
buffer. `hash` is 16 hex characters (64-bit FNV-1a) so a client can cache a
signature across polls.

### WebSocket

`GET /ws` upgrades to a WebSocket. `?password=<ui password>` is required when
`--ui-pass` is set. There are two modes:

**Row consumers (`?should_follow=true`)** get the classic log stream: the last
100 records as a `log_bulk`, then live batches as `log_bulk` messages, with a
`client_msg_status` after each (the client's cursor, whether it is following,
and the buffer stats). A row that is valid JSON equal to its payload no longer
ships a second copy: `json_content` is `null` when `content` is the JSON line
itself — parse `content` when `is_json` is true. Batches are identical for every
follower and are marshaled once per batch. A follower that falls behind drops
batches (the seq cursor in `client_msg_status` and the read API's `dropped` let
it catch up); a slow consumer never stalls the ingest. permessage-deflate
(RFC 7692) is negotiated when the client offers it.

**The Web UI (`?signal=1`)** is told only that records arrived and reads the rows
over HTTP: one frame per flush window,
`{"message_type":"new_data","seq":<newest seq>,"count":<records in the window>}`.
The counts coalesce — when a frame is already waiting, the next carries the
latest seq and the full count — and no rows, column rendering or bodies are
produced for a signal client.

`?should_follow=false` joins without following. Follow state is changed with
`POST api/client/set-status?status=following|stopped&from_cursor=1` (the UI's
pause/resume). The socket uses the same-origin check: a page on another origin
cannot open it, while a non-browser client (no `Origin` header) still can.
`--cors-origin` names origins that are admitted explicitly (a frontend served
from another port or host): the API answers their browser requests with CORS
headers and the socket accepts them; every other origin stays refused.

## Testing

```bash
go test ./...                    # unit tests, including the allocation budgets
go test ./tests/ -timeout 300s   # end-to-end: spawns the real CLI
./scripts/coverage.sh            # fail if backend coverage drops below 95%
./scripts/bench.sh               # benchmarks vs bench/baseline.txt; a regression fails
```

CI runs all four: `Go Tests`, a coverage gate, an `e2e` job and a benchmark
job (allocations and bytes only, on the Linux runner). The e2e suite runs the
actual binary in follow, forward, socket and stdin modes on ephemeral ports,
so it can run next to an instance you already have open.

### Performance regressions

Two gates make a change that costs time or memory visible:

- **Allocation budgets** live in the ordinary test run (`TestPerf…` in `http`,
  `columns`, `sources`): the incremental facet/histogram reads, the cached
  body materialize, the group extraction, the declarative `Evaluate` and the
  JSON line ingest, plus the struct sizes (`histMatch` 48 bytes, `Row` 56).
- **Benchmarks** are compared with the committed baseline:
  `make bench` (or `./scripts/bench.sh`) prints every benchmark against
  `bench/baseline.txt` and exits non-zero when the allocations, the bytes or
  (on the baseline's machine and Go version) the time regress. After an
  intended change, record the new baseline with `make bench-baseline`.
  Timings are only gated on the machine/Go version the baseline was recorded
  on; allocations and bytes are compared everywhere.

The recorded figures (the box, the local benchmarks, what changed and why) are
in [docs/performance.md](docs/performance.md).

`example-app` is a demo program and `tests/` is the e2e suite: neither contains
backend logic, so both are excluded from the coverage number.

## Development

One command builds everything, generates a random log file and serves the Web UI
pointed at it:

```bash
make dev
```

It installs what is missing (Go modules, UI dependencies), rebuilds only what is
stale, writes `.dev/app.log`, keeps appending to it so the UI streams live, and
opens the UI on <http://127.0.0.1:8123>. The layout from
[`dev/logdy.config.json`](dev/logdy.config.json) defines the table columns, the
facets and a middleware, so you can edit a handler and reload the page to see the
result.

By default it writes **100,000 lines** (a 21 MB file) and buffers all of them
(`--buffer-size 256M --max-message-count 200000`), so it is also a decent load
test: ingest takes about two seconds and nothing is dropped. The table shows the
newest 100 and follows the lines that keep arriving; everything else stays
reachable through the read API and the log browser that the "Load logs" button in
the top bar opens when following is paused:

```bash
curl 'http://127.0.0.1:8123/api/v1/records?after_seq=50000&limit=2'
```

Ask for another volume, rate or port:

```bash
make dev LINES=1000 RATE=10 PORT=9000            # small and quiet
make dev LINES=500000 BUFFER_SIZE=1G MAX_MESSAGES=600000   # stress run
```

`make help` lists the other targets: `setup`, `ui`, `build`, `docker`, `logs`,
`demo`, `test`, `test-e2e`, `check`, `coverage`, `fmt`, `clean`.

`make docker` is the quickest way to look at real container logs: it builds and
runs `logdy docker` against the local daemon, which brings the container layout
(columns and facets) with it.

```bash
make docker                                  # list containers, pick in the terminal
make docker CONTAINERS="api db"              # straight to these, last 1000 lines
make docker CONTAINERS=api TAIL=all          # whole history, keep following
make docker CONTAINERS=api FOLLOW=0          # snapshot, no following
make docker ALL=1                            # include stopped containers
```

It honours `PORT` like `make dev` (`make docker PORT=9000`), so two sessions can
run side by side.

The generated records look like this, and the scaffold filters on them:

```json
{"time":"…","level":"error","service":"billing","method":"GET","path":"/api/search","status":502,"duration_ms":612,"user_id":"u_0421","request_id":"req_7e6492","message":"upstream timeout"}
```

```text
level == "error"          status >= 500
duration_ms > 400         @contains(message, "timeout")
```

Prefer the built-in demo (no files involved):

```bash
go run . demo 1
```

You can read more about [demo mode](https://logdy.dev/docs/demo-mode).

If you would like to develop the Web UI, it lives in [`ui/`](ui) and is described in its [readme](ui/README.md).

## Building

This repository uses static asset embedding during compilation, so the UI is served from a single binary. The Web UI source lives in [`ui/`](ui) and builds directly into `http/assets`, which is committed so `go build` works without a Node toolchain:

```bash
cd ui && npm ci && npm run build   # writes ../http/assets
go build .
```

You only need to rebuild the UI when you change it.

The embedded UI is served by `http/static.go`: a file goes out gzipped when the
browser accepts it (the bundle shrinks about threefold), the hashed files under
`assets/` are `Cache-Control: immutable` for a year, and everything else
(`index.html`, the wasm, fonts) revalidates with an `ETag` (a `304` on a hit).
The bundle stays small on purpose: the layout handler compiler is sucrase (not
the TypeScript compiler), and the demo generator (faker) and the query wasm are
their own chunks, fetched only in demo mode.

Look at `http/embed.go` for more details on how UI is embedded into the binary.

For a local architecture build:
```bash
go build
```

## Releasing

The whole local flow (steps 1–4 below) is one command — run `make check`
first, a green `release` is not a green CI:

```bash
make release VERSION=X.Y.Z
```

It rebuilds the embedded UI, bumps the `release` file and the "Latest version"
line, builds every binary, commits and tags `vX.Y.Z`, and prints the two
remote commands that are left. The manual steps, for reference:

1. Rebuild the embedded UI so the committed assets match the sources (CI fails
   the build job if they don't):

   ```bash
   cd ui && npm ci && npm run build && cd ..
   ```

2. Bump the version in the `release` file and in the "Latest version" line at the
   top of this README.

3. Build the binaries for every architecture, including the Raspberry Pi targets:

   ```bash
   ./build_across X.Y.Z
   ./scripts/build_rpi.sh X.Y.Z
   ```

4. Commit, tag and push the tag:

   ```bash
   git commit -am "vX.Y.Z"
   git tag vX.Y.Z
   git push origin main --tags
   ```

   The tag is what publishes: `docker-publish.yml` builds
   `ghcr.io/logdyhq/logdy-core:vX.Y.Z` (and moves `latest`) only for `v*` tags.
   Merging to `main` runs tests and the Raspberry Pi cross-build check, nothing
   is published.

5. Publish the GitHub release with the binaries from `bin/`:

   ```bash
   gh release create vX.Y.Z bin/* --title vX.Y.Z
   ```
