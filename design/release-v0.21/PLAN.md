# Release v0.21 — docs, homepage, blog, demo: the plan

Date: 2026-12-23 · Status: proposal (two ways to proceed at the end)

## 0. Where we are

- Last tag: **v0.20.2** (11 Dec 2026). **185 commits** since — 79 touch `ui/`, 38 of
  them in the last two days (the UI revamp: restyle, timeline zoom/minimap/follow,
  sources/columns modal, theme switch, column resize, date picker).
- Release material for **v0.21.0** exists but nothing is cut yet:
  - `docs/blog/2026-12-22-v0.21.0.md` — a draft (`draft: true`) claiming "147
    commits since v0.20.2" and carrying a numbers table;
  - `docs/README.md` says "Written for v0.21.0";
  - `README.md`, `release` (`ghr v0.20.2 bin/`) and `ui/package.json` (0.20.2)
    still advertise **0.20.2**.
- Docs live in two places:
  - **this repo** — `docs/` (repo-side contracts: `sources.md`, `columns.md`,
    `read-api.md`, `websocket.md`, `operations.md`, `performance.md`) and the
    blog drafts in `docs/blog/`;
  - **the site** — `logdyhq/homepage`, VitePress project `logdy-docs/` (not
    cloned in this workspace): `docs/docs/**` pages, `docs/index.md` +
    `docs/.vitepress/theme/` (the homepage is a theme component),
    `docs/versions/` + `versions.json` (frozen: v0.20.0, v0.19.1),
    `scripts/build-docs.mjs` (builds latest at `/` + each frozen copy at
    `/<version>/`), `docs/.vitepress/config.js` (`buildEnd` writes
    `sitemap.xml` from `createContentLoader('**/*.md')`, plus a feed).
- Site docs IA today: Introduction (what-is-logdy, quick-start, demo-mode,
  golang-logs-viewer, logdy-systemd-service, how-tos) · Tutorial (blog posts) ·
  Guides (docker-monitoring) · Explanation (command-modes, following-logs,
  loading-logs, memory-buffer, timeline, docker-logs, columns, facets, traces,
  settings, features/*) · Breser (12 pages) · Reference (cli, code, go-config,
  rest-api, read-api).
- Demo: `demo.logdy.dev` is the UI build deployed to Cloudflare Pages
  (`.github/workflows/ui-demo.yml`). `?demo` swaps in `DemoDataSource`
  (generated records, two months + incidents, a stream of new lines). No
  backend, so the sources/columns wizard cannot be shown there.

## 1. The strengths to sell (one list every page draws from)

1. **It finds the logs already on the host.** `logdy service` detects ~24 source
   families (files, systemd/journald, pm2, nginx, apache, docker, k8s node
   logs, mysql/postgres/mongo, rsyslog, syslog/OTLP push…), lists concrete
   items with sizes and readability, and attaches the picked ones — a snapshot
   or a follower. Sources are YAML descriptors (`/etc/logdy/sources.d`).
2. **Fields become columns without JavaScript.** Declarative columns (path,
   type, layout). The load wizard samples the picked files, merges the fields
   and says in which files each appears, types them, marks facets, lets a path
   the samples never showed be added by hand, and has a JSON mapping and a
   plain-text parser when needed.
3. **The browser is just a client.** Everything the UI shows comes through the
   bounded read API (`/api/v1/records|facets|histogram|meta|buffer`) — the same
   one a script or an agent uses. The WebSocket is a *signal* (`ws?signal=1`),
   not a row stream. Password / API key / loopback auth.
4. **It answers in milliseconds because it remembers.** Facets and histograms
   are kept per question and updated from a seq watermark; a facet click is a
   *view* of the remembered matches; the chart and the sidebar share the state.
5. **Memory behaves.** Buffer budgets (now defaulting to 1,000,000 records),
   an idle reaper that clears the window, record bodies on disk, "Reset
   buffer" in the UI.
6. **The UI was rebuilt.** A single-view shell, virtual table (20px rows), the
   drawer (JSON, correlation, next/prev), the timeline chart with a minimap,
   pointer-anchored wheel zoom and drag zoom, the rows highlight that follows
   the table, grouped bars and bucket count, the sources/columns modal, the
   timeframe picker, a dark theme.

## 2. Sitemap: latest docs only

Today the latest build's `buildEnd` loads `**/*.md` from `docs/` — which
includes the frozen copies under `docs/versions/**` — so `dist/sitemap.xml`
lists previous-version URLs, and every frozen build writes a `sitemap.xml` of
its own under `dist/<version>/`. Change (site repo, one small PR):

- filter the sitemap loader to the latest tree: skip `versions/**` (and any
  `/v\d/` path) in `config.js`'s `buildEnd`;
- write `sitemap.xml` only when `VITEPRESS_BASE` is `/` — the frozen builds
  keep their pages, lose their sitemap;
- the frozen pages get `noindex, follow` and keep their canonical on the
  latest page (that is how a search engine resolves an old page anyway);
- acceptance: `grep -c '/v0\.' dist/sitemap.xml` is 0 and `dist/v0.20.0/`
  has no `sitemap.xml`; the version picker still works.

## 3. The new docs outline

Task-first; keeps the current URL shape (`/docs/...`) where a page survives so
links and search results do not rot. New pages are marked **new**, rewritten
ones **rewrite**.

**Get started**
- What is Logdy — *rewrite*: one Go binary, the host's logs, the UI, the API.
- Quick start — *rewrite*: install, `logdy service`, the UI in 30 seconds, the
  first attach (sources → columns → load).
- Demo mode — *rewrite*: what the demo shows, what is mocked.
- Install / systemd service — *update*: `logdy service` and the unit.

**The UI** (*new section* — the big gap)
- Tour: top bar (timeframe, playback, sources, columns, theme), table, drawer,
  sidebar, chart.
- Table: columns, resize, row marks, raw line, paging, stick-to-bottom, jump.
- The drawer: JSON view, correlation, next/prev, the field menu.
- Facets: counts, facet toggles, sorting, selection semantics.
- The timeline: zoom (drag, wheel, minimap), the timeframe filter vs the view,
  the rows highlight and auto-follow, grouped bars, buckets, tooltips.
- Picking sources & columns: the split-pane modal, row expansion, items,
  snapshot vs keep-following, buffer budget, reset, the columns wizard
  (fields, by-hand fields, mapping, parser), preview.
- Theme & keyboard.

**Sources** — *rewrite from `sources.md`*: `logdy service`, the descriptors
(YAML), each family with a real example, attach/detach API, rotation and
truncation, push inputs (syslog, OTLP), docker lifecycle follow.

**Columns & parsing** — *rewrite from `columns.md`*: declarative columns, type
+ layout, facets, the wizard's outputs, middlewares/code, examples from the
built-in sources.

**Filtering & searching** — Breser pointer + the facets + correlation; the
`traces` page.

**Time** — timeframe presets and the picker, the chart's view vs filter,
what "follow the rows" and "reset zoom" mean.

**Read API & WebSocket** — *update*: the full `/api/v1/*` set, auth, scan
semantics, incremental state, the signal socket, three recipes (agent tail,
script, dashboard).

**Operations** — *update*: memory, buffer budgets, reaper, flags, permissions,
troubleshooting.

**Reference** — file/flag/config schemas, REST endpoints, Go config (the
Breser reference stays as it is).

**What's new / Releases** — the v0.21 post + a "v0.20 → v0.21" upgrade page
(what moved in the UI, new defaults such as the 1M-record buffer).

## 4. Homepage outline

The homepage is `docs/index.md` + a custom theme component — a rewrite, not an
edit of the markdown hero.

1. **Hero** — "Your logs are already on this host. Logdy turns them into a UI —
   without shipping them anywhere." One command (`logdy service`), a 10-second
   capture of the new flow: Sources → Columns → the table + chart.
2. **What it is** — three lines: single Go binary; detects + follows sources; the
   browser is a client of the same read API.
3. **Six cards** = the strengths in §1, each with one concrete number
   (facet click 52 ms, histogram 10–15 ms, 6 trader files 1.35–1.67 s each, 1M
   buffer, 22× declarative facets over the JS ones, one binary).
4. **A 30-second demo** — the sources modal + columns wizard + the chart
   (links to the demo, which now has mock sources).
5. **Compare** — one short table: `tail`/`grep`/`jq` vs Logdy (read the
   current "vs" copy; keep it honest: local, single binary, no SaaS).
6. **Install** + **Docs** + **Blog** + **GitHub**.

## 5. Release blog post (v0.21.0)

Start from `docs/blog/2026-12-22-v0.21.0.md` (already structured) and:

- update "147 commits" to the real count at the tag, and the date/canonical;
- add **"The browser, rebuilt"** — the UI revamp: the sources/columns modal, the
  chart (minimap, zoom, the highlight that follows the table), the theme
  switch, the table/drawer work — with the before/after numbers where they
  exist (facet click 320 ms → 52 ms is already in "The numbers");
- **numbers** (grounded in `docs/performance.md`, commit + machine named):
  sidebar 51–72 ms first / 0.7–2.6 ms repeat; histogram 164 ms → 102–136 ms
  first, 10–15 ms repeat; facet click 320 ms → 52 ms, 28 ms repeat; a
  facet-filtered page 1.78 s → ~0.3 ms; 6 trader files 26.9 s → 1.35–1.67 s
  each; the bench table (declarative facets 300 ns vs goja 6.9 µs, full load
  16.7 ms vs 185 ms);
- re-measure the day of the tag: `./scripts/bench.sh` on the Apple silicon box,
  the reference box's reads on the 3-vCPU Scaleway (the live trader instance
  works: `curl` the endpoints, or `scripts/dev.sh` with generated traffic);
- keep the upgrade notes section; add "what moved in the UI".

## 6. Demo UI: mock data for the new flows

`demo.logdy.dev` is the same UI build with `?demo`; today only the records are
mock. Add:

- **a mock sources API**: `client.sourcesList / sourcesSample / sourcesAttach /
  sourcesDetach` backed by a demo table when `demoMode` — a dozen plausible
  detections (nginx, pm2, journald, docker, otlp, mysql…) with items, sizes,
  readable/unreadable, errors; `sample` returns lines + fields; `attach`
  reports progress and lands in "loaded". The Sources modal and the whole
  columns wizard then work end-to-end in the demo.
- **the demo data**: keep the two months + incidents; the demo layout already
  produces columns `ts/level/msg/data.msg`; make sure the incidents give the
  chart peaks to zoom into;
- the demo bar: the existing Start/Stop/Add-100 controls stay; the sources
  mock's "Reset buffer" empties it;
- deploy: the `ui-demo.yml` workflow (`workflow_dispatch`) → Cloudflare Pages
  `demo-logdy-dev`.

## 7. Release mechanics (checklist)

1. bump `ui/package.json` (and the lock) to 0.21.0;
2. final `docs/performance.md` numbers + the blog post + commit count;
3. `docs/README.md` ("Written for v0.21.0") verified, README quick-start and
   feature list updated;
4. `make check` (Go + UI + e2e), then `make release VERSION=0.21.0` — rebuilds
   the UI, bumps `release` + the README's "Latest version" line, builds every
   binary, commits and tags;
5. `git push origin main --tags`; `gh release create v0.21.0 bin/* --title v0.21.0`;
6. the site: sitemap fix + docs + homepage → deploy; freeze the previous docs
   (v0.20.2 — `versions.json` has v0.20.0 and v0.19.1; freeze 0.20.2), set
   `logdy_version` to 0.21.0;
7. publish the blog post (flip `draft`, date, canonical), the demo redeploy.

## 7a. Progress (updated as the work lands)

- **sitemap** — done, site repo branch `sitemap-latest-docs` (`f8ab2af`): latest
  sitemap 440 → 150 URLs, no `/versions/`; frozen builds write no sitemap/feed.
  Verified with `npm run docs:build`. Not pushed.
- **demo mock sources** — done in `f7f8530`: `demo-sources.ts` answers the sources
  endpoints in demo mode, the wizard/attach/reset work, generated lines carry a
  `ts`. Live build deployed; the demo site itself is the `ui-demo.yml` workflow.
- **docs revamp** — site repo branch `docs-v0.21`: 11 pages (timeline, sources
  new, columns, settings, miscellaneous, facets, loading-logs, quick-start,
  demo-mode, what-is-logdy, performance new) + command-modes; new screenshots
  (ui-overview, sources-panel, columns-wizard, chart-zoom).
- **homepage** (`1285812`): NewIn → "New in 0.21" with the three cards, the
  Service step is `logdy service`, the features list gains the sources, the
  declarative columns, "it remembers" and the dark theme, the docs cards point
  at the new pages.
- **release post** (`1285812`): `blog/post/logdy-new-version-announcement-v021.md`
  + the blog index entry — sources, columns wizard, the rebuilt browser, the
  signal socket, the facet model, the buffers, the numbers table, upgrade notes.
- **site freeze** (`caeaee5`): `versions.json` v0.20.2 frozen from main,
  `logdy_version` 0.21.0; the build now makes 4 trees (latest + 3 frozen).
- **the release** (local): `ui/package.json` 0.21.0 (`a363bd0`), then
  `make release VERSION=0.21.0` → commit `aa2af44` "v0.21.0" + tag **v0.21.0**,
  `release` = `ghr v0.21.0 bin/`, README "Latest version: 0.21.0 (23 December
  2026)", binaries in `bin/` for all 7 targets (`logdy --version` → 0.21.0).
  The Makefile's release commit now stages new files too (`git add -A`): the
  rebuilt UI's asset filename changes, and `git commit -am` left it untracked —
  fixed in the same commit (the tag was re-pointed at the amended one).
  Deployed the release build to the instance (serves `index-_yyTWS9N.js`,
  sources re-attached, 224,074 records).
- **published** (2026-12-23): v0.21.0 pushed to github.com/logdyhq/logdy-core
  (main + tag) — the GitHub release is
  https://github.com/logdyhq/logdy-core/releases/tag/v0.21.0 with the eight
  binaries, the Docker image built from the tag (GHCR publish: success), and
  the site's main (`73b33b1..ae4f6ff`) deployed via `publish-logdy.yml` to
  Cloudflare Pages — logdy.dev shows "New in 0.21", the new docs pages and the
  release post; the sitemap is latest-only (153 URLs, no `/versions/`, the
  frozen trees write none). `Deploy UI demo` (ui-demo.yml) succeeded:
  demo.logdy.dev serves `index-_yyTWS9N.js` with the mock sources.
- **CI after the push**: UI Tests and build, Cross-build Raspberry Pi, Docker
  Publish and the site publish all green; Go Tests was red on the bench gate
  (pre-existing since 2026-12-15) — **fixed in `08fd826`**: the scan chunk
  buffers were a sync.Pool, so a GC emptied it and the next walk allocated a
  fresh 229 KB chunk inside the measured loop (the B/op flap: 625..1085 on the
  Mac, 771/919/770 in CI). They are now kept by the ClientsStruct (up to four,
  per walk reuse); the histogram/facet benchmarks warm up before `ResetTimer`;
  bench_compare.py allows 0.1 % on the allocation count (the full-load
  benchmarks' channel batches drift ~15 on 31k/3.4M); baseline regenerated.
  CI result: all 44 benchmarks within budget — histogram 601 → 602 and 312 → 313
  B/op, 9/5 allocs (was 779 → 950 / 449 → 605). `go test ./...` passes.
  Note: `http.test` (a 61 MB test binary) is tracked in the repo from before —
  profiling runs overwrite it; restored, worth untracking at some point.
- **known leftover**: a stale Cloudflare edge cache still answers
  /v0.20.0/sitemap.xml (the old frozen sitemap, `?x=1` shows the file is gone
  from the deployment; `x-robots-tag: noindex`, s-maxage 7 days).

## 8. Two ways to proceed

### Variant A — docs first, one release (recommended)

Site PR 1: sitemap fix. Site PR 2: docs revamp (new IA + pages, freeze 0.20.2,
version picker). Site PR 3: the homepage. Demo PR (logdy-core): mock sources.
Then the numbers (bench + reference box) → `docs/performance.md` + the blog
post → `make release VERSION=0.21.0` → GitHub release → publish the post,
deploy the site, deploy the demo.

- **Pro**: the release ships with matching docs, homepage, blog and demo; the
  sitemap is fixed once; one announcement.
- **Con**: the tag waits for the site work (the homepage + the docs are the
  long pole); a slip in the site repo delays the release.

### Variant B — release first, docs follow

Numbers → `make release VERSION=0.21.0` now (the release ships the new UI and
the API today), GitHub release, publish the blog post (it covers the backend
changes already) and deploy the site with it; then, as follow-ups: the sitemap
fix, the docs revamp, the homepage, the demo mock data (site PRs + demo PR).

- **Pro**: users get the new UI today; the release does not depend on the site
  repo; each later step is small.
- **Con**: for a while the docs/homepage/demo describe the old UI, the sitemap
  still lists previous versions, and the announcement links to old docs.

## 9. Open questions

- Version to cut: **0.21.0** (the pending draft) — or 0.22.0 if 0.21.0 is
  considered taken?
- The site repo: clone + branch `logdyhq/homepage` (the token for the org is
  on this machine at `/Users/piotrosinski/logdy-gh-token.txt`).
- Numbers source: re-measure on the same 3-vCPU Scaleway box (the live
  trader instance) and the local Apple silicon bench?
- Freeze 0.20.2 as the previous version (there is v0.20.0 and v0.19.1 in
  `versions.json` today)?
- Screenshots/GIF for the homepage and the docs: capture from the new UI
  (a small Playwright script against the demo) or reuse the old ones?
