# Security

## Reporting a vulnerability

Use the private report form:
<https://github.com/logdyhq/logdy-core/security/advisories/new> — please do not
open a public issue for a vulnerability.

A report is fastest to confirm when it names the version, the command line (the
mode, `--ui-ip`, whether `--ui-pass` and `--api-key` were set), the request and
the response.

Logdy's threat model in one paragraph: the **UI password** (`--ui-pass`) protects
the UI and the read API; the **API key** (`--api-key`) protects the ingest
endpoint (`POST /api/log`) and the read API; a non-loopback bind without
`--ui-pass` is refused at startup. Without either secret, the loopback bind is
the whole trust boundary. The read API's `Host` allow-list (anti-DNS-rebinding),
the same-origin check on the mutating UI endpoints and the WebSocket's origin
check are what stop a web page from reaching a loopback Logdy.

## Acknowledgements

Security reports that led to fixes, with thanks to the reporters:

- **2026-12** — layout save reachable without authentication (stored column
  JavaScript), the read API ignoring `--ui-pass` on loopback, WebSocket
  cross-site hijacking, and an arbitrary-file read through the sources attach
  API. Reported by [@arwangpopularr](https://github.com/arwangpopularr).
  Fixed in **v0.21.0** (layout save, WebSocket origin check, sources attach
  allowlist) and **v0.21.2** (the read API requires the UI password on loopback
  too).
