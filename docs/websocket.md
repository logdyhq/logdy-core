# WebSocket protocol

`GET /ws` upgrades to a WebSocket. It is the live channel for both the browser
UI and external row consumers; there is no other streaming endpoint.

## Authentication and origin

- `?password=<ui password>` is required when the process runs with `--ui-pass`.
  A missing or wrong password is refused with `403` **before** the upgrade.
- The origin check is the same-origin rule: a browser page on another origin
  gets `403` on the upgrade. Non-browser clients (no `Origin` header) connect
  normally, and `--cors-origin` adds origins that are admitted explicitly
  (the API answers those with CORS headers too).
- The connection has a 1 MiB read limit. The server does not require the client
  to send anything; control frames (ping/pong/close) are handled.
- The API key (`--api-key`) is **not** accepted on this endpoint — only the UI
  password.

## Modes

The query picks what the socket receives:

| Query | The socket gets | Who uses it |
| --- | --- | --- |
| `?signal=1` | arrival signals only (`new_data`), no rows | the browser UI |
| `?should_follow=true` | the last 100 rows, then live rows | agents, scripts, the older UI path |
| `?should_follow=false` (default) | the last 100 rows, no live following | scripts that only tail |

### Signal mode (`?signal=1`)

The first frame is the join handshake:

```json
{"message_type": "client_joined", "client_id": "a1b2c3"}
```

Then, once per flush window (the buffer's bulk window), the socket receives:

```json
{"message_type": "new_data", "seq": 4711, "count": 37}
```

`seq` is the newest sequence number when the frame was produced and `count` is
how many records the window covers. Signals coalesce: if a frame is still
waiting when the next window closes, one frame replaces it with the latest seq
and the full count. No rows, no column rendering and no bodies are produced for
a signal client — the UI then reads `GET /api/v1/records` (and the facets and
histogram) over HTTP. The client id is what the UI attaches as the
`logdy-client-id` header for the client-scoped endpoints (`api/client/load`,
`api/client/peek-log`, `api/client/set-status`), not a security credential.

### Row-consumer mode (`?should_follow=true`)

The join handshake is followed by a `log_bulk` with the last 100 records (a
`messages` array of the `/api/v1/records` item shape plus the legacy fields),
then a `log_bulk` per batch as records arrive. After each batch the client gets
a `client_msg_status` with its cursor, whether it is following, and the buffer
stats.

- **`json_content` dedup**: on a row that is valid JSON, `json_content` is
  `null` when the JSON text is the content itself; parse `content` when
  `is_json` is true. A record with an appended JSON payload keeps both fields.
- **Delivery**: the branches are identical for every follower and are marshaled
  once per batch. A follower that falls behind drops batches (bounded queue) —
  it never stalls the ingest. Use the cursor from `client_msg_status` and the
  read API's `dropped`/`after_seq`/`cursor` to catch up.
- **Compression**: permessage-deflate (RFC 7692) is negotiated when the client
  offers it; row consumers usually want it, signal clients do not need it.
- **Columns** are rendered server-side when the layout defines them; `columns`
  in the `/api/v1/meta` response describes what the client should expect.

`?should_follow=false` joins without following. A following client can be
paused/resumed from the UI with `POST api/client/set-status?status=following|stopped&from_cursor=1`
(and `api/client/load` / `api/client/peek-log` for paging and row peeking).

## Minimal clients

```js
// the UI's signal socket
const ws = new WebSocket(`ws://localhost:8080/ws?signal=1&password=${password}`)
ws.onmessage = (e) => {
  const m = JSON.parse(e.data)
  if (m.message_type === "new_data") refreshRows()
}
```

```python
# a row consumer (websockets library)
uri = f"ws://localhost:8080/ws?should_follow=true&password={password}"
# read frames: client_joined, log_bulk (messages), client_msg_status
```

## Failure behaviour

- Refused upgrade: `403` for a missing/wrong password or a foreign `Origin`.
- A reconnect should start from the read API (`after_seq`/`cursor`), because the
  socket's initial tail is only the last 100 rows.
- The server never sends `new_data` to a `should_follow=true` client and never
  sends `log_bulk` to a signal client.
