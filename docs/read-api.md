# Read API

The `/api/v1/*` endpoints are the bounded read side of the buffer: what the
browser UI, an agent or a script use to answer a question without copying the
whole window.

The machine-readable contract is the server's own OpenAPI document:
`GET /api/openapi.json` (`?format=yaml`) describes every operation — this read
API, the buffer, the sources, the docker picker, the layout, the export, the
ingest and `GET /api/v1/ui-link` — with the same parameters, limits and auth
described here. The same operations are MCP tools (`logdy mcp` over stdio,
`POST /mcp` over HTTP). See [agents](agents.md).

## Authentication

| Configuration | Request | Result |
| --- | --- | --- |
| any | `?password=<UI password>` or `Authorization: Bearer <UI password>` | 200 |
| `--api-key` set | missing header | `401 {"error":"Missing 'X-API-Key' header with the api key"}` (or the configured header name) |
| `--api-key` set | wrong key | `401 {"error":"Invalid api key"}` |
| `--api-key` set | `Authorization: Bearer <key>` | 200 |
| `--api-key` set (no `--ui-pass`) | no credentials, even on loopback | 401 |
| `--ui-pass` set, no `--api-key` | no credentials (or a wrong password), **even on loopback** | `403 {"error":"The read API requires the UI password (or --api-key) when --ui-pass is set"}` |
| no password, no key, loopback bind | any | 200 |
| no password, no key, non-loopback bind | any | `403 {"error":"The read API requires --api-key unless Logdy is bound to loopback (--ui-ip 127.0.0.1)"}` |

Precedence: the UI password, then the API key (if set), then the loopback rule.
The loopback rule is for an instance with **no** configured secret: a reverse
proxy on the same host reaches Logdy over loopback, so a configured `--ui-pass`
applies there too.
`--ui-pass` + `--api-key` accepts either credential. `/api/v1/buffer` and the
WebSocket accept only the UI password. A non-loopback UI needs `--ui-pass`: the
browser cannot send the API key.

Requests whose `Host` is neither `localhost`, an IP literal nor the host of a
`--cors-origin` origin are refused (anti-DNS-rebinding), and `q` is capped at 4 KiB.

## `GET /api/v1/meta`

```json
{"generation":"kQvB7xJc1mZp","first_seq":151,"last_seq":200,"next_seq":201,
 "records":50,"bytes":5234,"records_limit":100000,"bytes_limit":33554432,
 "dropped_total":150,"ts_sorted":true,"engine":"github.com/logdyhq/breser v0.1.0",
 "columns":[...],"columns_error":"...", "rss_bytes":156565504,"mem":{"heap_live":...}}
```

- `generation` changes per process; cursors embed it and a cursor from another
  process is refused (`409 {"error":"process restarted"}`).
- `ts_sorted` is false when a backdated/replayed feed made timestamp ranges
  not binary-searchable (reads still return the right records).
- `columns` / `columns_error`: the compiled layout columns and why a layout did
  not compile (it is then left out).
- `rss_bytes` / `mem`: the footprint breakdown (0 where `/proc` is unavailable).

## `GET /api/v1/records` parameters

| Parameter | Meaning |
| --- | --- |
| `limit` | records to return, default 50, max 500 |
| `bytes` | payload budget, default 256 KiB, max 1 MiB |
| `scan` | records to examine: a positive cap, or `all` (the whole window, progress via `/api/v1/scan-status`). Default 20000. With a facet selection, `scan=all` **stops at the page** (the selection is index-backed); add `facets=1` to count over the whole window |
| `q` | a [Breser](https://logdy.dev/docs/breser) query over `{data, raw, ts, origin}`, max 4 KiB |
| `from` / `to` | ms timestamps that bound the **scan**; when timestamps are in order the read binary-searches the window |
| `facet` | repeatable `Name:value`; values of one name OR, different names AND, matched against the facet index (never the body) |
| `facets` | `facets=1` adds the facet counts over the examined window |
| `columns` | `columns=0` skips the layout column rendering |
| `order` | `desc` for newest first; default `asc` |
| `after_seq` / `cursor` | continue after a seq / after a seq bound to the generation |
| `before_seq` | page backwards: the newest matches with a seq below this |
| `around_seq` + `before`/`after` | context around one record (default 5/5, max 500 each) |

Response: `items` (the record shape: `seq`, `ts`, `content`, `raw`, `is_json`,
`json`, `origin`, `columns`), `first_seq`, `last_seq`, `dropped`, `scanned`,
`returned`, `truncated`, `next_cursor`, `next_after_seq` and `elapsed_ms`.
`next_after_seq` advances over records that were **scanned**, including ones the
query filtered out, so a page that matches nothing still makes progress.

A facet-only page does not materialize bodies; a `q` query walks and filters.
Ordering is ascending by default: a client that wants the newest first sends
`order=desc` (the UI always does).

## `GET /api/v1/facets`

Counts the values of every faceted column **over the whole buffer** for the
same `q`/`from`/`to` — never a page. Parameters: `q`, `facet` (repeatable),
`from`/`to`, `scan` (**absent or 0 means uncapped**; `all` is rejected). The
response carries `facets` (per column: `[{value, count}]`), `facet_records`,
`scanned`, `elapsed_ms`. Facet selection is self-excluding per group: the
selected name keeps its siblings and their counts; other groups narrow.

Counts are incremental: the same question later counts only newly arrived
records, and the response is always the absolute count. The caches are capped
(4 questions, 8 views, 64 MB); an evicted question is recounted on demand.

## `GET /api/v1/histogram`

Parameters: `q`, `facet`, `from`/`to`, `buckets` (default 100, max 500), `group`
(a facet name or `origins`), `scan` (0 = uncapped). Response: `buckets` over the
time axis, `matched`, `groups` when grouped (`groups[].values`), `scanned`,
`elapsed_ms`. Grouping by a facet splits every bucket; `(none)` is a missing
group value. The chart's `facet` selection is a view of the remembered matches,
not a new question.

## `GET /api/v1/signatures`

Fingerprints of the matching records' message patterns (the "signatures"
panel): `q`, `facet`, `from`/`to`, `scan` (default 20000, must be >= 1).
Response: `signatures` with counts and samples, `scanned`, `elapsed_ms`.

## `GET /api/v1/scan-status`

The progress of the heavy reads: a map keyed by operation (`records`, facets,
histogram, …) with `running`, `scanned`, `total`, `elapsed_ms`; when a service
is attached it also reports the source loading under `sources`. Poll it while a
`scan=all` query runs; the read itself still answers when the scan completes.

## `POST /api/v1/buffer`

`{"records": <n>, "bytes": <n>}` changes the running buffer limits (0 keeps the
current value; the byte limit is clamped to its allowed range) and returns
`{"records_limit": n, "bytes_limit": n}`. Guarded by the UI password (not the
read-API middleware).

## Origins

Every record carries its origin labels; the synthetic facet `origins` indexes
them: `origin_source_<source>` (plus `|<file base>` for file tails),
`origin_container_<name>`, `origin_file_<name>`, `origin_port_<port>`,
`origin_na`. It is selectable on records/facets/histogram like a column facet
and `group=origins` splits the chart.
