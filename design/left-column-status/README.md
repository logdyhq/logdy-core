# Left column — status & actions (4 variants)

> **Status:** reviewed — **variant A was picked and implemented** (see
> [Implemented](#implemented-variant-a)). The four directions replace the
> current left-column control block (buffer stats + bar, loaded/read lines,
> Export/Reset buttons, Sort facets) with a **single-line status** and **one
> context menu under one icon**, plus one load-state visualization that never
> shifts the layout. Review artifact: `.lavish/left-column-status.html`.

## The problem

Today the top of the left column is a stack of controls:

```
225,543 records · 41.1 MB of 256.0 MB · process 118.5 MB   ← stats line
[━━━━━━━━━━                                            ]    ← buffer bar
loaded 225,543 lines                                        ← source load result
read in 0 ms                                                ← last read
[Export messages] [Reset all filters]                      ← actions
Sort facets [Label] [Count]                                 ← facet order
level (3)  …                                                 ← facets start here
```

- ~190px of the 320px column is spent before the facets list starts.
- Every heavy backend op (search, facet count, chart, source load) inserts its
  **own** bar + text line: searching shows two or three of them at once, the
  block grows/shrinks by 30–60px per operation and the facets below jump while
  the user is reading them.
- Status is spread over three lines (`records · MB · process`, `loaded lines`,
  `read in ms`).

## What the area must still do

- Say what the buffer holds: records, used/limit bytes, process, dropped.
- Say what the last read/load did: lines read, elapsed.
- Offer: export messages, reset all filters, sort facets (label/count), reset
  correlation filter (when active), collapse column.
- Show **one** load state for any operation in flight, and **never move** the
  content below while it runs.

## The four variants

| | Menu trigger | Status line | Load indicator | Space used |
|---|---|---|---|---|
| **A — slim line + kebab, top rail** | `⋯` at the line's right | one line, top of the column; counts idle / op text while loading | 2px rail above the line — its height is always reserved | ~34px |
| **B — the line is the menu; fill inside the row** | the status line itself (chevron) | one line, top; counts + `searching… 42%` while loading | 2px fill along the row's bottom edge, inside its height | ~32px |
| **C — corner menu, status pinned at the bottom** | `⋯` at the top-right corner (next to the collapse `«`) | one line, sticky footer at the bottom of the column | 2px rail on the footer's top edge | top: 0px, footer ~40px |
| **D — one icon; everything in the menu** | one icon at the corner (collapse moves into the menu) | inside the menu (single line at its top) | ring around the icon while loading | 0px |

All four put the same content in the menu: **Export messages · Reset all
filters · Sort facets (Label/Count) · Buffer (records, MB of limit) · Process
RSS · Last read (lines · ms)**. The correlation-filter reset appears in the
menu only when a correlation filter is active (its state shows as a dot on the
icon, not a line). A full buffer adds a "N oldest dropped" line in the details.

### A — slim line + kebab, top rail

```
225,543 records · 41.1 MB of 256.0 MB          ⋯  «
━━━━━━━━━━━━━━░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░
```
- Idle: the line shows the counts; the rail is an empty 2px track.
- Loading: the line becomes `searching… 42% · 96,000 of 200,000 lines`; the
  rail fills. Any number of concurrent ops still produce **one** rail and
  **one** text: the leading op is named, the rest are in its tooltip.
- No layout movement: the rail row and the one-line height are always in the
  DOM; the icons are out of flow (absolute, top-right).
- Trade-off: the counts are replaced by the operation text while loading (they
  remain in the menu).

### B — the line is the menu; fill inside the row

```
225,543 records · 41.1 MB                        ⌄  «
───────────────────────────────┈┈┈┈┈ (fill)
```
- The single line is the button: click anywhere on it to open the menu; the
  chevron at its end is the affordance. Hover tints the row.
- Loading: the line shows `225,543 records · searching… 42%`; a 2px fill runs
  along the row's own bottom edge — no extra row is added.
- Trade-off: no separate icon; the busy text only carries the % (the lines
  scanned are in the tooltip/menu). Less discoverable than a kebab.

### C — corner menu, status pinned at the bottom

```
                                              ⋯  «
(level) (Source) (…facets fill the column…)

━━━━━━━━━━━━━━░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░
225,543 records · 41.1 MB of 256.0 MB
```
- The top of the column is only the two corner icons (existing `«` collapse +
  the new `⋯`); facets start immediately.
- The status line is a sticky footer: always visible at the bottom of the
  column, in the same place; the rail sits on its top edge.
- Loading: the footer line becomes the operation text and the rail fills —
  the facets above never move.
- Trade-off: the status is far from where the eye enters the column; the foot
  costs ~40px permanently.

### D — one icon; everything in the menu

```
                                              ⋯ (ring while loading)
(level) (Source) (…facets fill the column…)
```
- One icon at the top-right corner is the whole area. The menu opens with the
  single-line status at its top, then actions and details; "Collapse column"
  moves into the menu too.
- Loading: the icon gets a 22px progress ring around it (the only indicator);
  the tooltip carries the operation text.
- Trade-off: zero space, most minimal — but the counts are a hover away, and
  collapsing is a menu item instead of a chevron.

## Recommendation

**A** — it answers both asks directly: a single one-line status and one menu
icon, with one stable rail for any load state. The rail's 2px is always in the
layout, so nothing jumps; the menu keeps every action and the details the old
lines carried. **C** is the pick if the top of the column must stay free for
facets; **D** is the most extreme cleanup and best if the counts are only
occasionally wanted. **B** is a middle ground whose only weakness is that the
menu trigger is less visible.

Shared in every variant: only the leading operation is named while loading
(text + one indicator), the rail is reserved (no movement), the correlation
filter and dropped-records states become a dot on the icon + menu item, and the
collapse chevron stays where it is today (except D, where it joins the menu).

## Files

- `variants.html` — self-contained mockups; `?variant=A|B|C|D|current&state=idle|busy|menu`.
  `current` renders today's block for reference.
- `screenshots/` — `full-{v}-{state}.png` (1440×900) and `side-{v}-{state}.png`
  (360px-wide, 2× sidebar crop used by the review page). Captured with
  `cd ui && node scripts/capture-left-column.mjs`.
- The mockups use the app's light-theme tokens (`ui/src/style.css`); the data is
  the same 225,543-record fixture in every variant.

## Implemented (variant A)

Picked in the review: **A — slim line + kebab, top rail**.

- `ui/src/App.vue`: the whole counter block is one `.counter` with a single
  `.counter-text` line and a reserved 2px `.counter-rail`; the corner has the
  `⋯` menu (new `ui/src/components/icon/Dots.vue`) next to the existing
  collapse chevron. The menu holds Export messages, Reset all filters, Sort
  facets (Label / Count), the correlation-filter controls when active, the
  dropped-records warning, and the details: Buffer (records · MB of limit),
  Process RSS, Loaded lines, Last read. Esc / outside click closes it.
- Line logic: the line names the leading operation that reports real progress
  and has run for more than 400ms (`leadingOp`, `STATUS_SETTLE_MS`), so the
  routine facet recount every second and quick page reads never blink it.
  Idle it shows `N records · X MB of Y MB`; hover (title) lists every
  running op with its match count plus the buffer/read details.
- One indicator only: the rail is the load state for every operation; the
  per-panel `.panel-progress` bars in `Facet.vue` and `TimelineChart.vue` were
  removed with their CSS.
- Nothing moves: the rail's height is part of the column; the top bar is now
  `flex: 0 0 auto` so the table's row count can no longer shrink the shell and
  nudge the whole window by a few pixels when a search changes the row count.
- Screenshots of the shipped result: `screenshots/implemented-*.png`.
- Tests: `ui/e2e/toolbar.spec.ts` covers the menu (contents, Escape, export,
  sort) and the stable status line; `filtering.spec.ts` reads the counters
  from `.counter-text`.

## The whole sheet

After the column pick the same language was applied to the **entire style
sheet** (`ui/src/style.css` + `ui/src/app.scss` + the component style blocks),
not just the left column.

**Tokens** (one set per theme, `body.light` / `body.dark` in `style.css`):

| token | light | dark | used for |
|---|---|---|---|
| `--bg` | `#f8f8f8` | `#1b1b1b` | the canvas |
| `--panel` | `#fbfbfb` | `#1f1f1f` | top bar, table header, sticky headers |
| `--surface` | `#ffffff` | `#272727` | modals, menus, inputs, buttons, the drawer |
| `--line` / `--line-soft` | `#d6d6d6` / `#e8e8e8` | `#3c3c3c` / `#2d2d2d` | menu borders / hairline dividers |
| `--font` / `--text-muted` / `--text-secondary` | `#303030` / `#56606b` / `#4a4a4a` | `#e8e8e8` / `#9aa3ad` / `#c4c4c4` | text |
| `--info` / `--info-strong` / `--info-soft` | `rgb(145,155,186)` / `#7e88b4` / `#eceef6` | slate blues | the one accent: rail, selected facets, primary buttons |
| `--danger` / `--ok` / `--amber` | `#ff8282` / `#3f9a4f` / `#a5701c` | lighter variants | states (always paired with a label) |
| `--shadow` / `--shadow-lg` | soft two-layer shadows | deeper | menus / modals |

**Elements** (`style.css`): 13px Inter base, one button shape (white chip,
hairline border, 8px radius, fills grey on hover; `.primary` uses
`--info-strong`), inputs/selects/textareas (surface + `--line` border, 8px
radius, `--info-strong` focus), thin theme-aware scrollbars, links in
`--info-strong`.

**Surfaces restyled** (screenshots `screenshots/restyle-*.png`):

- top bar: 50px panel with hairline bottom, white chip buttons, the search
  field centred at 620px max, quiet icon buttons, the timeframe chip; search
  errors float under the field (they no longer squeeze the input or grow the
  bar), and the bar is not a stacking context so date pickers and context menus
  still rise above the table header;
- chart: bars in `--info`, overlay labels/hover/legend/zoom chips as white
  hairline cards instead of dark chips, hairline divider, grip and handles from
  the same tokens;
- sidebar + facets: the new status line/rail/menu, 11.5px facet items, selected
  values tinted `--info-soft` with the accent stripe;
- log table: mono 11.5px, 20px rows kept exactly (the virtual list's
  `ROW_HEIGHT`), hairline row dividers drawn as inset shadows, uppercase muted
  header on `--bg`, hairline column-resize handles;
- modals and dialogs: white `--surface` cards with `--line` borders and
  `--shadow-lg`; the sources picker, columns wizard, docker picker, date picker,
  feedback/auth/confirm dialogs and the log drawer all follow the tokens;
- menus: the column menu, chart dropdowns, context menus and the drawer's field
  menu share one card (surface, `--line`, 10px radius, `--shadow`, 12px items);
- demo / update bars: quiet `--info-soft` bands instead of purple;
- the dark theme carries the same tokens, so every surface follows it.

Tests: the theme guard (`ui/src/theme.test.ts`) now asserts both theme blocks
define `--text-muted`, `--surface` and `--line-soft`; visually the badge, table,
facets, timeline, menus, modals and drawer were checked in both themes. Unit
303, e2e 87.
