# Chart zoom — view only, wheel + drag

The timeline used to be three states behind one control: the **view** (the span
the histogram is read over), a **timeframe filter** (the datepicker, sent to
every read and bounding the scroll) and a **cursor** (the table window).
Dragging on the chart wrote the filter *and* re-zoomed the view; the band that
drew the filter carried a move grip and two resize handles; every interaction
with it ended in `applyTimeframe`, so the scroll stopped at the band's edges
and the numbers wandered while you dragged.

## The model now

| state | home | controls |
|---|---|---|
| **view** (zoom) | `viewRange` | drag across the chart, wheel over it (anchored at the pointer), **Reset zoom** |
| **filter** (timeframe) | `datepicker` — the chip in the top bar | date picker (presets, from/to), the chip's × |
| **window** (cursor) | `loadCursor` | scroll, or a click on a bar |

- A drag selects the new view: no handles, no grip, no filter. The view is the
  drawn range exactly; dragging again inside it drills deeper.
- The wheel zooms around the moment under the pointer (`zoomAt(anchorMs,
  factor)`), ×0.5..×2 per event from the wheel delta, clamping to the buffer
  (the whole buffer is the unzoomed state) and to a 1 s minimum. Bursts are
  coalesced into one histogram read (60 ms).
- **Reset zoom** clears the view only. A timeframe picked in the chip still
  filters the reads (and centres the chart on its span); clearing the chip
  returns everything to the whole buffer. Its span stays visible on the chart
  as a read-only tint (`.timeline-filter`), not a control.
- The rows-on-screen highlight (`.timeline-reading` + the lit `.active` bars)
  still wraps the rows on screen, but it no longer vanishes when they are
  outside the charted view:
  - the band is never thinner than `READING_MIN_PX` (8px) and never hangs past
    the right edge — a screenful of a three-hour buffer is 0.04% of a week's
    chart, and a clipped hairline is not a mark;
  - the rows that run past the view are marked at the edge (`.timeline-rows-
    marker`, `‹ rows` / `rows ›`); clicking it calls `store.revealRows(range)`,
    which pans the view to the rows at the current zoom span (or widens the view
    just enough to hold a spread wider than the span). So zooming elsewhere or
    scrolling the table past the view leaves a clickable marker instead of
    nothing at all.
- Clicking a bar still moves the table window there; the highlight is then
  drawn where the loaded rows land (clamped to the edge if they spill).
- The bar tooltip hangs **beside** the bar (right of its edge, flipped to the
  left when that side has no room, pulled back inside the chart) instead of
  centred over it — the pointer stays on the bar it is explaining. Its width is
  measured after the series rows render, so the side is chosen from the real
  box. `.timeline-hover.left` flips via `translateX(-100%)`.
- The label: `N matching` (whole buffer), `zoomed · N in view` (view only),
  `N in window · M in view` (a chip timeframe; "in window" is the filtered
  count, "in view" the histogram's count in the charted view).

## Code

- `ui/src/store.ts`: `zoomTo(rangeMs)`, `zoomAt(anchorMs, factor)`,
  `resetZoom()` (view only), `revealRows(range)` (pan/widen the view to the
  rows on screen); `applyTimeframe` still centres the view on a timeframe and
  `clearTimeframe` returns to the whole buffer; `zoomOut` and the view history
  are gone; `scheduleHistogram` coalesces wheel reads.
- `ui/src/components/TimelineChart.vue`: the selection band, grip, handles and
  `startMove` are gone; `filterBand`/`filterBox` draw the timeframe tint;
  `dragBox` draws the drag in progress; `onWheel` emits `zoomstep`; drags emit
  `zoom`; `rowsOffView` drives the edge markers and emits `rows`; the step-out
  chip is removed and `Reset zoom` stays.
- `ui/src/timeline.ts`: `hitTestSelection`, `dragUpdate`, `dragToRange`,
  `selectionToRange` removed; `viewRangeOf(selection, firstTs, lastTs)` turns a
  drag into the view range (ms).
- `ui/src/app.scss`: `.timeline-filter` and `.timeline-drag` replace
  `.timeline-selection` / `.timeline-grip` / `.timeline-handle`; the zoom-out
  chip style is gone.

## Tests

- Unit: `store.test.ts` "zooming the timeline" (drag zoom without filtering,
  clamping, the whole buffer as unzoomed, wheel anchor maths, reset keeps the
  timeframe, chip timeframe centre/padding and open ends),
  `timeline.test.ts` `viewRangeOf`.
- E2E: `e2e/timeline.spec.ts` (drag zooms the view and does not filter, the
  view becomes the drawn range, drawing again drills deeper, the wheel
  stretches around the pointer, reset zoom, the timeframe tint, dragging inside
  the zoomed view zooms deeper) and `e2e/toolbar.spec.ts` "zooming the chart"
  (drag without filtering, wheel in/out, reset keeps the timeframe); the
  timeframe/facet agreement tests now pick "Past 1 day" from the chip instead
  of dragging a band. "the highlighted bars" covers the edge marker after a
  zoom, the marker click bringing the band back, and a bar click inside the
  zoomed view drawing the highlight.
- Unit: `store.test.ts` "revealing the rows" (pan keeps the zoom span, a wider
  spread widens the view).
