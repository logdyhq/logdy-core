# Layout, columns and the parser

Logdy renders records with the **layout** the UI saves: `logdy.config.json` in
the process's working directory, or the file `--config` names. The server reads
it, compiles it, applies it to every record (at ingest for facets and
middlewares, at read for the rendered cells) and reloads it when the file
changes. A layout that does not compile is reported as `columns_error` on
`GET /api/v1/meta` and left out until it does.

## Schema

```json
{
  "settings": {
    "middlewares": [
      {"id": "m1", "name": "Drop healthchecks", "handlerTsCode": "(line) => line.data.path === '/health' ? null : line"}
    ]
  },
  "parser": {"tsCode": "(line) => ({ts: line.split(' ')[0], level: line.split(' ')[1], message: line.split(' ').slice(2).join(' ')})"},
  "columns": [
    {"id": "level", "name": "Level", "from": "level", "type": "string", "faceted": true},
    {"id": "ms", "name": "Duration", "from": "context.ms", "type": "number"},
    {"id": "when", "name": "When", "from": "when", "type": "timestamp"},
    {"id": "ok", "name": "OK", "from": "flags.ok", "type": "bool"},
    {"id": "raw", "name": "Raw", "handlerTsCode": "(line) => ({text: line.raw})"}
  ]
}
```

## Declarative columns (no JavaScript)

`from` is a dotted path into the **record's JSON payload** (the parsed line —
not the query envelope). `type` is one of:

| `type` | Value | Rendered as |
| --- | --- | --- |
| `string` (default) | any | the string value |
| `number` | JSON number | the number |
| `bool` | JSON boolean | `true`/`false` |
| `timestamp` | seconds, millis, a date string, or the record's stamped ts | `YYYY-MM-DD HH:MM:SS` (or `dateFormat`) |

- `dateFormat`: a Go time layout pins the shape — the reference time written
  the way the values are (`"2006-01-02T15:04:05.999-0700"` for
  `2026-10-22T00:12:48.939+0200`; `-07:00` where the offset has its colon,
  `.999` for a fraction). Leave it out — or write `"auto"`, which is the same
  thing — to detect these shapes: RFC 3339 (`…Z`, `…+02:00` — the offset
  needs its colon), `2006-01-02 15:04:05` with or without fraction and offset,
  `2006-01-02T15:04:05` (those without an offset), `2006-01-02 15:04`,
  `2006-01-02`, the CLF web-server shape (`02/Jan/2006:15:04:05 -0700`) and
  the syslog timestamp (`Jan  2 15:04:05`). A value none of them matches is an
  `error` cell until the shape is pinned; the rendered text is
  `YYYY-MM-DD HH:MM:SS` in the value's own offset (fraction and offset are
  dropped from the display).
- A wrong-typed value becomes an `error` cell (the page still loads); a missing
  path is an empty cell.
- `faceted: true` indexes the column's value at ingest. The facet's name is the
  column's **`name`**; `GET /api/v1/facets` counts it over the whole buffer and
  `facet=<name>:<value>` selects it on records, facets and the histogram.
- A column with `from` never runs JavaScript. `handlerTsCode` is the escape
  hatch (below). `hidden: true` keeps the column computed (and its facet) but
  out of the table.
- `width: "max"` lets the column take the width the others leave (a number is
  the width in pixels, the default 150); the table then stretches to its
  container.
- `origins: ["origin_source_nginx", "origin_source_files|access.log"]` scopes
  a column to origins: it is shown only while the origins facet has one of
  those values selected, so different files can have different columns in one
  window. A column without `origins` shows for every origin; with no origin
  selected nothing is narrowed. The origins facet values are
  `origin_source_<source>` (with `|<file base>` for file sources),
  `origin_container_<name>`, `origin_file_<path>`, `origin_port_<port>` and
  `origin_na`.

## Settings worth knowing

- `settings.correlationIdField` names the column that is the correlation key;
  `settings.paintCorrelationIdCell` tints that cell and
  `settings.paintCorrelationRow` tints the whole row with the key's colour
  (the row's context menu toggles it).
- The UI's row context menu has **Show context** — the records around that
  seq, unfiltered (`GET /api/v1/records?around_seq=<seq>&before=10&after=10`) —
  and `n` / `p` jump to the next / previous marked row.

## JavaScript columns and the parser

- `handlerTsCode` is a function `(line) => ({text, isJson, style, facets, error,
  allowHtmlInText})`. It runs in a goja sandbox (no host file/network APIs), with
  a **100 ms per-record timeout** (the record loop is interruptible); a throw
  becomes an `error` cell. `allowHtmlInText` is an explicit opt-in for the UI to
  render the cell's text as HTML.
- `parser.tsCode` is `(line) => ({...fields})` (a whole object, not a column
  cell) used for plain-text inputs: the object becomes the record's payload for
  the declarative columns and facets, and the timestamp it returns stamps the
  record. The parser's top-level code and every column wrapper are compiled with
  a deadline — a layout with a top-level loop fails to compile instead of
  hanging the process.
- `settings.middlewares[].handlerTsCode` is `(line) => line` and runs **before
  the record is buffered**, so it can rewrite `content`, `json_content` or `ts`;
  returning `null` drops the line, throwing keeps it unchanged.

## Rendering and the API

- `GET /api/v1/meta` lists the compiled `columns` and reports `columns_error`.
- Every `/api/v1/records` item carries `columns` keyed by column id, using the
  cell shape the UI renders (`text`, `isJson`, `style`, `facets`, `error`).
  `columns=0` skips the rendering for callers that only want raw records.
- The WebSocket row stream (`should_follow=true`) carries the same rendered
  columns.
- Facet counts are indexed server-side from the column declarations, so the UI
  and the API see identical counts.

## Where layouts come from

- The UI's Preferences/load wizard saves `logdy.config.json` (through
  `POST api/config/save`, which requires the UI password and a same-origin
  request).
- `columns/loader.go` watches the file (a throttled stat) and compiles a new
  layout on change; the layout epoch invalidates the facet/histogram caches so
  answers stay consistent with the columns.
- A layout with only JS/old columns keeps working; declarative and JS columns
  can be mixed in one layout.
