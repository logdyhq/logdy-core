# Agents: the API, the schema and MCP

Logdy is meant to be used by an agent as well as by a person: the same
operations the browser calls are a documented HTTP API, the operations are MCP
tools, and a link the agent sends opens the very sample it is talking about in
the UI.

## One table, three faces

`http/api_spec.go` holds the operations of the server — the read API, the
buffer, the sources panel, the docker picker, the layout save, the export, the
ingest, the bootstrap status and the UI's client plumbing. Three things are
built from it:

| from the table | how |
| --- | --- |
| the router | `HandleHttp` registers the operations from the table, with the middleware their `Auth` calls for: a route cannot exist without an entry |
| the OpenAPI document | `GET /api/openapi.json` (`?format=yaml`) — OpenAPI 3.0.3, response schemas reflected from the Go types the handlers encode, the security schemes, the tags and the shared failure responses |
| the MCP tools | one tool per operation the table marks (`Tool`): the tool's `inputSchema` from the operation's parameters and JSON body, the annotations from the table's flags (`readOnlyHint`, `destructiveHint`, `idempotentHint`) |

Guards run in `go test`:

- the document validates as OpenAPI (`kin-openapi`);
- every registered route is in the schema (or is `/ws`, `/api/openapi.json`,
  `/mcp` or the embedded UI) and every schema operation is a registered route;
- each operation's `security` is the auth its handler enforces;
- live read responses (meta, records, facets, histogram, signatures,
  scan-status) validate against their response schemas;
- the MCP tool list equals the tool-marked operations, and every tool's input
  schema equals the operation's parameters and body.

A handler that changes a shape, a parameter added without the table, a tool
without an operation — each fails one of those before it ships.

## Authentication

The read operations take the API key (`--api-key`) or the UI password
(`--ui-pass`) as `Authorization: Bearer <secret>`, or the UI password as
`?password=` (what the browser sends). The password-guarded operations
(buffer, sources, docker, config save, export) take the UI password only; the
ingest (`POST /api/log`) takes the API key. With no secret configured the API
is served on a loopback bind only.

`POST /mcp` and `logdy mcp` take the same credentials; the per-operation rules
still apply per tool call, so an API key can read but cannot reset the buffer.

## MCP: stdio and HTTP

`logdy mcp` is a stdio MCP server over a running Logdy: the tools are the
running instance's operations and a call becomes an HTTP request to it.

```bash
logdy mcp --url http://127.0.0.1:8080 --password "$LOGDY_UI_PASS"
logdy mcp --url http://127.0.0.1:8080 --api-key "$LOGDY_API_KEY"
```

Flags or environment: `--url` (`LOGDY_URL`, default `http://127.0.0.1:8080`),
`--password` (`LOGDY_UI_PASS`), `--api-key` (`LOGDY_API_KEY`).

`POST /mcp` on the running server is the same protocol over streamable HTTP
(stateless, JSON responses). Both answer `initialize` (the protocol version is
negotiated), `tools/list`, `tools/call`, `ping`; notifications get no answer.

The tools, in the table's order: `meta`, `records`, `facets`, `histogram`,
`signatures`, `scan_status`, `ui_link`, `buffer_limits`, `buffer_reset`,
`sources_list`, `sources_attach`, `sources_detach`, `sources_fields`,
`sources_sample`, `docker_containers`, `docker_attach`, `docker_detach`,
`config_save`, `log_download`, `log_ingest`, `status`.

A tool call is the operation: `records` with `{limit, q, from, to, facet,
order, scan, after_seq, before_seq, cursor, around_seq, before, after, bytes,
facets, columns}` is `GET /api/v1/records` with those parameters; a body
(`sources_attach` with `{sources, items, follow, reset}`) is the JSON body. A
failed request is a tool result with `isError` and the API's error body, not a
protocol error; an unknown tool, an unknown argument or an unknown method is a
JSON-RPC error.

## Links to the UI

An agent that found something can hand the person a link to the same view:

`GET /api/v1/ui-link?q=<Breser>&record=<seq>` → `{"url": "http://<host>/?q=…&record=…&from=…&to=…"}`

The URL is on the server's own host and path prefix; with `record` the window
is the record's timestamp ±5 s unless `from`/`to` are given (milliseconds). The
UI reads the parameters on load: `q` fills the search bar, `from`/`to` set the
timeframe, `record` opens that record's drawer once the page holds it.

## What the agent can do

The full scope: every operation of the UI is an operation of the API and a
tool — search and read records, count facets, draw the histogram, group
signatures, inspect the buffer's meta and scan status, change the buffer
limits, reset the buffer, list/attach/detach/sample sources, pick docker
containers, save the layout, export the buffer, ingest records, read the
bootstrap status, and build UI links.

## Pointers

- [`copilot.md`](copilot.md) — the in-UI copilot: the same operations as tools,
  plus the view changes.
- [`read-api.md`](read-api.md) — the read API's parameters and semantics.
- [`sources.md`](sources.md), [`websocket.md`](websocket.md),
  [`columns.md`](columns.md) — the other repo-side contracts.
- [logdy.dev/docs/agents](https://logdy.dev/docs/agents) — the reader-facing
  page: an MCP client entry, examples.
