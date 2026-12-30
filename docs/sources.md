# Native log sources

`logdy service` turns the process into a log service: it detects the log sources
present on the host, lets the UI (or the API) attach the concrete items, and
follows them. This is the mode the systemd unit/installer uses.

```bash
logdy service                # detect and serve the sources panel
logdy service --sources /etc/logdy/sources.d   # custom descriptors
logdy service --attach nginx --auto            # attach at startup / open the UI auto-loaded
logdy service --detect-only                    # print what would be detected and exit
logdy service /var/log/app.log                 # a custom location, offered as `files`
logdy service "/opt/logs/*.log" /srv           # a glob and a directory
```

## Files from the command line

Arguments to `logdy service` are file locations the built-ins do not know about.
They become the `files` source: a tail source whose items are the files (and
globs, and every file directly inside a directory argument) that exist, with
their sizes and dates — listed in the Sources panel like any other source and
loaded through the same wizard. Read from the beginning and followed; a line
that parses as JSON carries its fields, anything else is kept as text. Records
get `origin.source = files` and the file's path.

A path that matches nothing leaves the source unmatched and is reported in the
startup output (`! <path> matched no files`). Files named here replace a
descriptor called `files` from `/etc/logdy/sources.d`.

## Detection, items and permissions

Detection runs the built-in descriptors (docker, journald/units, pm2, nginx,
apache, mongodb, …) plus anything in `--sources`. A detection reports whether a
source is matched and **readable**, and lists its **items**: files (with size
and dates) or systemd units. The UI's Sources panel shows the same list; the
installer adds the service user to `docker`, `systemd-journal` and `adm` groups
when present, and detection honestly reports a source it can see but not read.

## Descriptor YAML

Built-ins live in the repository; a custom descriptor names a source, a
detection, the resolution of paths, and how to read/parse/map the lines:

```yaml
source: myapp
description: My app's logs
detect:
  - dir: /var/log/myapp
list:
  files: ["/var/log/myapp/*.log"]
read:
  type: tail            # tail | journal | exec | stream | push
  full_read: true       # read the existing content on attach
  paths: ["/var/log/myapp/*.log"]
parse:
  type: json            # json | plain | logfmt | regex
  ts_field: ts
map:
  source: myapp
  service: "{service}"
  level: "{level}"
```

`read.type: tail` follows files with rotation/truncation handling;
`journal` reads a unit; `exec`/`stream` run/read a command; `push` starts a
listener (syslog or OTLP). `parse` turns the line into fields; `map` attaches
labels (the origin fields; `origin.source` shows in the Origins facet).
`Descriptor.Validate` rejects a broken descriptor at load time.

## Items, attach, detach, reset

- `GET api/sources` → `{detections, attachments}` (requires the UI password
  when set; 503 outside service mode).
- `POST api/sources/attach`
  `{"sources":["myapp"],"items":{"myapp":["/var/log/myapp/app.log"]},"follow":true,"reset":false}`
  - `sources` is required; `items` restricts the pick to items the source's
    **detection lists** (an arbitrary path is refused — a pick cannot read a
    file the source did not offer); `follow:false` loads a snapshot;
    `reset:true` detaches everything and clears the buffer first;
    `tail_lines: N` loads only the last N lines of each existing file, or the
    last N entries of the journal (0 is all of it) — a big rotated log can be
    loaded from its recent end.
  - Unknown sources, already-attached sources and bad items are reported per
    source/item in `results[]` — one failure does not fail the request.
- `POST api/sources/detach {"source":"myapp"}` → `{detached, removed, attachments}`;
  detaching removes that source's records from the buffer.
- `GET api/sources/fields?source=myapp&item=<id>` → the field inventory (presence,
  kind, samples) the parser has seen. `GET api/sources/sample?source=…&item=…&lines=100`
  returns sample lines and fields. Both are UI-password guarded.
- `GET api/v1/scan-status` reports the backfill progress under `sources`
  (`running`, `scanned`, `total`).

## Push inputs

Attaching a `push` source starts a listener: syslog (UDP/TCP) and OTLP — JSON
(`POST /v1/logs` on the OTLP receiver; protobuf answers 415, put an OTel
Collector in front for protobuf). The listeners bind **127.0.0.1** by default
(`:5514`/`:4318`); set the descriptor's `read.push_addr` to `0.0.0.0:<port>` to
receive from the network — an unauthenticated ingest surface, so keep it on a
trusted network or behind a firewall. Request bodies are bounded; the receiver
has the same server timeouts as the main HTTP server.

## Docker

`logdy docker` (or the docker source in service mode) follows container
lifecycle events and opt-in resource stats, and the Docker API endpoints
(`api/docker/containers|attach|detach`) are UI-password guarded like the sources
API. Container refs are URL-escaped; the daemon decides what exists.

## Security notes

- The API passwords/keys and the read API auth are described in
  [read-api](read-api.md); the WebSocket in [websocket](websocket.md).
- The sources API accepts only detection-listed item ids (a hardening fix) and
  refuses cross-origin requests.
- A non-loopback UI needs `--ui-pass`; the process refuses to start without
  it. A reverse proxy must listen on localhost, forward an IP Host or have its
  name in `--cors-origin` because of the Host allow-list.
