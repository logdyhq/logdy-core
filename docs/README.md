# Technical documentation

Repo-side contracts that change with the code: the read API, the WebSocket
protocol, the layout/columns schema, the buffer and operations model, and the
performance figures. The product site is [logdy.dev](https://logdy.dev); the
README is the overview and quick start, and links here for the details.

Written for **v0.23.1**. The module requires **Go 1.26** to build or to use as a
library.

| I want to… | Read |
| --- | --- |
| run on a host, attach files/units/containers, read fields | [sources](sources.md), [README](../README.md) |
| call the buffer from an agent or a script | [Read API](read-api.md) |
| hand an agent the API, the MCP tools or a UI link | [Agents](agents.md) |
| talk to the logs from the Web UI's copilot | [Copilot](copilot.md) |
| write a live client (rows or just arrival signals) | [WebSocket](websocket.md) |
| author a layout: columns, facets, parser, middlewares | [Layout and columns](columns.md) |
| understand counts, selection and the chart | [Read API: facets/histogram](read-api.md), [README](../README.md#facets) |
| tune memory, buffers, the reaper | [operations](operations.md) |
| interpret or reproduce the numbers | [performance](performance.md) |

## Contracts that span the docs

- **Auth**: the UI password (query `password=` or `Authorization: Bearer
  <password>`) unlocks the read API; with `--ui-pass` set the password is
  required even on loopback (a reverse proxy on the same host reaches Logdy
  over loopback); with `--api-key` the key is required even on loopback;
  without either, reads work only on a loopback bind. The
  WebSocket and `/api/v1/buffer` accept the UI password only. A non-loopback UI
  needs `--ui-pass` (a non-loopback start without it is refused). The
  remembered password is opt-in; the status endpoint only returns the layout
  to an authenticated caller.
- **Scan semantics**: `/records` defaults to 20000 records, accepts a cap or
  `all`; facets/histogram treat absent (`0`) as uncapped and reject `all`. A
  facet-only records page with `scan=all` stops at the page unless `facets=1`.
- **`json_content`**: on the row stream it is `null` when the content is the
  JSON line itself; use `content` when `is_json` is true. `/api/v1/records`
  still exposes the parsed document as `json`.
- **One table, three faces**: `http/api_spec.go` is the source of the router's
  routes, of `GET /api/openapi.json` (OpenAPI 3.0.3, response schemas reflected
  from the Go types) and of the MCP tools (`logdy mcp` over stdio, `POST /mcp`
  over HTTP). `go test ./http` fails when a route, the schema or a tool's input
  schema disagrees with the table; the MCP endpoint's credentials are the API's
  (`Authorization: Bearer` or `?password=`), and a tool call runs the same
  handler a request runs.
- **Origins and CORS**: the same-origin rule guards the WebSocket and the
  mutating endpoints; `--cors-origin a,b` (scheme://host[:port]) admits those
  origins explicitly on the API (CORS headers, preflight) and the socket, and
  their host names pass the Host allow-list.
  Empty by default. A record's origin label is the origins facet's value;
  a column's `origins` scopes it to that selection.
- **Tail loads**: `POST api/sources/attach` takes `tail_lines: N` — the last N
  lines of each existing file instead of the whole file (0 = whole).
- **The reaper**: 10 minutes without a data read clears the buffer; attached
  sources keep following and backfill holds it off; the metadata poll does not
  reset it.

## Conventions

Update this directory together with the code: endpoint, flag, frame or semantic
changes belong in the same commit as the implementation. Protocol tables are
normative; the performance numbers are commit- and machine-specific and name the
commit they came from. Release posts are drafted in [`blog/`](blog/README.md).
