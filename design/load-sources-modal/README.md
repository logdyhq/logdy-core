# Load sources modal — 4 UX variants

> **Status:** the review picked **B — Split-pane explorer**. It is implemented in
> `ui/src/components/SourcesPicker.vue`: a 43% list column, the live preview
> filling the right pane, the Sources / Columns tabs, the "Pick … on the left,
> preview on the right" hint, source rows with counts, a pinned timestamp and
> field rows on the columns step, and the footer summary with keep-following /
> Next: columns → and ← Sources / Load N files →. The modal now fills the
> viewport with 100px gutters (the mockup's 1060px width was the starting
> point). The columns step also carries the per-field facet toggle (the funnel
> icon), and a loaded buffer shows the red "Reset buffer". The static mockups
> below are the design record; the shipped modal follows B's layout with the
> app's own tokens. Real captures:
> `screenshots/implemented-step1.png` (sources + live preview) and
> `screenshots/implemented-step2.png` (columns + preview).
>
A design exploration for the two-step **Load sources** modal:

1. **Source selection** — pick sources and the files/units under them.
2. **Column selection** — decide which fields become columns (the timestamp is required).

`variants.html` is a single self-contained mockup (app's own light-theme tokens from
`ui/src/style.css`); pick a variant and step with the query string:

```
variants.html?variant=A&step=1     variants.html?variant=A&step=2
…variant=B, C, D
```

Screenshots are in `screenshots/` (1440×900, the product-screenshot size) and were
captured with:

```bash
cd ui && node scripts/capture-load-modal.mjs
```

The mockups use one shared fixture (a host with nginx, pm2, journald, a custom
`myapp` source and an unreadable mongodb; four files picked, ~60k lines):

- **Sources**: nginx (access.log, error.log), pm2 (api-out.log, api-error.log,
  worker-out.log), journald (nginx.service, ssh.service), myapp (app.log),
  mongodb (not readable — needs the `adm` group).
- **Fields**: `ts` timestamp, `level`, `service`, `msg` suggested; `status`,
  `latency_ms`, `host`, `method`, `path`, `request_id` more.
- **Preview**: three sampled lines.

## The problem

The current flow puts the source table in the Sources panel and then swaps the
whole view for a separate "Step 2 of 2 · Columns" wizard pane. The step jump loses
the selection context, the source list hides items behind chevrons, and the column
step is a long list with no preview of what the table will look like. The four
variants explore different answers to: *what am I loading, what will the table
look like, and how do I change my mind?*

| | A — Guided stepper | B — Split-pane explorer | C — Card gallery + chips | D — Compact sheet |
|---|---|---|---|---|
| **Flow** | linear: step header, Back/Continue | both steps in the same frame; tabs | linear, "Step 1 of 2" pill | tabs + dense rows, search-first |
| **Sources** | table rows with expandable items | left list, preview always on the right | 2-column cards, items inline | dense rows with inline items |
| **Columns** | field rows + type select, preview beside | field rows, preview beside | toggle chips: Suggested / More fields | dense field rows + timestamp pinned + preview strip |
| **Preview** | in step 2 (right pane) | always visible in both steps | in step 2 (below the chips) | compact strip in step 2 |
| **Modal width** | 900px | 1060px | 960px | 780px |
| **Best for** | safe default, occasional users | power users, repeated loads | first-run, broad audience | operators who load often |
| **Cost** | columns need a second click before seeing them | widest modal; needs samples in step 1 | cards take vertical space with many sources | denser, less explanatory |
| **Risk** | lowest | medium | medium | low |

## Recommendation

Start with **B (split-pane)**: the always-visible preview is what makes the two
steps feel like one decision, and it is the only variant that shows the resulting
table while you are still choosing sources. Fold in **C's Suggested / More fields
grouping** in the Columns pane (one visual "we picked these for you" answer),
**A's footer summary** (files · size · lines + keep-following) and keep **D's
search-first, keyboard hints** as a later enhancement. A is the fallback if the
wider modal is a constraint.

## What this is, and is not

- These are **static mockups** with real app tokens and fake data — not Vue
  components yet. The chosen direction would become `LoadSourcesModal.vue` (or
  replace the SourcesPanel + wizard-pane pair in `SourcesPicker.vue`).
- The two steps map 1:1 to the existing API flow: `GET api/sources` (detections +
  items), `GET api/sources/fields` / `GET api/sources/sample` (the wizard's
  samples), `POST api/sources/attach` (`sources`, `items`, `follow`, `reset`).
- Constraints already in the code: the timestamp is required for the chart, the
  load replaces the buffer (`reset`), columns are applied at ingest, and "keep
  following" is the `follow` flag.
