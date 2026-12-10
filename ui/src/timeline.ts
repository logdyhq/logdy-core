/**
 * Helpers for the log timeline chart.
 *
 * The chart shows counts per time bucket over the whole buffer and doubles as the
 * timeframe selector: a drag across it becomes a time range. The conversions
 * between pixels, fractions and timestamps live here so they can be tested
 * without a browser.
 */

/** Maps a timestamp into 0..1 across the charted range. */
export const tsToFraction = (ts: number, firstTs: number, lastTs: number): number => {
    if (lastTs <= firstTs) {
        return 0
    }

    return Math.min(1, Math.max(0, (ts - firstTs) / (lastTs - firstTs)))
}

/** Maps a 0..1 position back to a timestamp. */
export const fractionToTs = (fraction: number, firstTs: number, lastTs: number): number => {
    const clamped = Math.min(1, Math.max(0, fraction))

    return Math.round(firstTs + clamped * (lastTs - firstTs))
}

/**
 * The selected range as the timeframe stores it: whole seconds, ordered, with a
 * minimum width so a sloppy click cannot collapse to an empty range.
 */
export const dragToRange = (
    startFraction: number,
    endFraction: number,
    firstTs: number,
    lastTs: number,
): { from: number, to: number } => {
    const start = Math.min(startFraction, endFraction)
    const end = Math.max(startFraction, endFraction)

    const from = Math.floor(fractionToTs(start, firstTs, lastTs) / 1000)
    const to = Math.ceil(fractionToTs(end, firstTs, lastTs) / 1000)

    return { from, to: Math.max(to, from + 1) }
}

/** Bar heights scaled to the tallest bucket, with a floor so a single record shows. */
export const barHeights = (counts: number[], height: number): number[] => {
    const max = counts.reduce((peak, count) => Math.max(peak, count), 0)

    if (max === 0) {
        return counts.map(() => 0)
    }

    // Square root, not linear: one burst (a file read, a restart) would otherwise
    // flatten every other bucket into an invisible line. The bar still grows with
    // the count, it just does not let a single spike own the chart.
    return counts.map(count => (count === 0 ? 0 : Math.max(1, Math.sqrt(count / max) * height)))
}

/** Label for one bucket, used in the tooltip. */
export const bucketLabel = (index: number, firstTs: number, bucketMs: number): string => {
    const start = new Date(firstTs + index * bucketMs * 1000)

    return start.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit" })
}

/** How many bars a chart of this width can carry at a comfortable bar width. */
export const BARS_PER_PIXEL = 1 / 8

export const MIN_HISTOGRAM_BUCKETS = 16
export const MAX_HISTOGRAM_BUCKETS = 300

/**
 * The number of bars to ask the backend for.
 *
 * By default it follows the width of the chart: a bar is ~8px wide, so a wide
 * window shows the shape of the log and a narrow one does not turn into noise.
 * An explicit choice (the control on the chart) wins, clamped to what is both
 * readable and what the backend accepts.
 */
export const bucketsForWidth = (width: number, override = 0): number => {
    if (override > 0) {
        return Math.min(MAX_HISTOGRAM_BUCKETS, Math.max(MIN_HISTOGRAM_BUCKETS, Math.round(override)))
    }

    if (!Number.isFinite(width) || width <= 0) {
        return MIN_HISTOGRAM_BUCKETS
    }

    const byWidth = Math.round(width * BARS_PER_PIXEL)

    return Math.min(MAX_HISTOGRAM_BUCKETS, Math.max(MIN_HISTOGRAM_BUCKETS, byWidth))
}

/** A selection on the chart, both ends as fractions of the chart width. */
export type TimelineSelection = { from: number, to: number }

export type DragMode = "create" | "move" | "resize-left" | "resize-right"

export type DragState = {
    mode: DragMode
    /** Where the pointer went down, as a fraction. */
    anchor: number
    /** The selection when the drag started. */
    initial: TimelineSelection
}

/**
 * What a pointer down at `fraction` means for the current selection.
 *
 * The edges get a grab zone of `handleWidth` pixels, the rest of the band moves
 * the whole window, and everywhere else starts a new selection.
 */
export const hitTestSelection = (
    fraction: number,
    selection: TimelineSelection | null,
    chartWidth: number,
    handleWidth = 10,
): DragMode | "inside" | "outside" => {
    if (!selection) {
        return "outside"
    }

    const handle = chartWidth > 0 ? Math.max(0.004, handleWidth / chartWidth) : 0.01

    if (Math.abs(fraction - selection.from) <= handle) {
        return "resize-left"
    }
    if (Math.abs(fraction - selection.to) <= handle) {
        return "resize-right"
    }
    if (fraction > selection.from && fraction < selection.to) {
        return "inside"
    }

    return "outside"
}

/** Applies a pointer position to the drag in progress. */
export const dragUpdate = (state: DragState, fraction: number): TimelineSelection => {
    const x = Math.min(1, Math.max(0, fraction))

    switch (state.mode) {
        case "move": {
            const width = state.initial.to - state.initial.from
            const delta = x - state.anchor

            // the window keeps its width and stops at the edges
            let from = state.initial.from + delta
            from = Math.min(1 - width, Math.max(0, from))

            return { from, to: from + width }
        }
        case "resize-left": {
            const to = state.initial.to
            const from = Math.min(x, to - 0.005)

            return { from: Math.max(0, from), to }
        }
        case "resize-right": {
            const from = state.initial.from
            const to = Math.max(x, from + 0.005)

            return { from, to: Math.min(1, to) }
        }
        default: {
            return { from: Math.min(state.anchor, x), to: Math.max(state.anchor, x) }
        }
    }
}

/** The drag started from `dragState`, as a timeframe in whole seconds. */
export const selectionToRange = (
    selection: TimelineSelection,
    firstTs: number,
    lastTs: number,
): { from: number, to: number } => dragToRange(selection.from, selection.to, firstTs, lastTs)

const two = (value: number): string => String(value).padStart(2, "0")

/**
 * The time range a bucket covers, formatted for the tooltip.
 *
 * The precision follows the bucket width: two months of data has day-wide
 * buckets, a busy minute has second-wide ones, and the label should not pretend
 * otherwise.
 */
export const formatBucketRange = (index: number, firstTs: number, bucketMs: number): string => {
    const start = new Date(firstTs + index * bucketMs)
    const end = new Date(firstTs + (index + 1) * bucketMs)

    const day = (date: Date) => date.toLocaleDateString(undefined, { month: "short", day: "2-digit" })
    const clock = (date: Date) => `${two(date.getHours())}:${two(date.getMinutes())}`
    const clockWithSeconds = (date: Date) => `${clock(date)}:${two(date.getSeconds())}`

    if (bucketMs >= 24 * 3600 * 1000) {
        return `${day(start)} – ${day(end)}`
    }

    if (bucketMs >= 3600 * 1000) {
        // hour-wide buckets: the day of the start is enough
        return `${day(start)} ${clock(start)} – ${clock(end)}`
    }

    if (bucketMs >= 60 * 1000) {
        return `${day(start)} ${clock(start)} – ${clock(end)}`
    }

    return `${day(start)} ${clockWithSeconds(start)} – ${clockWithSeconds(end)}`
}

/**
 * One edge of a selection, formatted for the drag labels.
 *
 * When the selection spans more than a day the date matters; inside a day the
 * clock is what you are aiming at, with seconds because the drag is precise.
 */
export const formatTimelineEdge = (ts: number, selectionSpanMs: number): string => {
    const date = new Date(ts)
    const day = date.toLocaleDateString(undefined, { month: "short", day: "2-digit" })
    const clock = `${two(date.getHours())}:${two(date.getMinutes())}`

    if (selectionSpanMs >= 24 * 3600 * 1000) {
        return `${day} ${clock}`
    }

    // inside half an hour, seconds are what you are aiming at
    if (selectionSpanMs >= 30 * 60 * 1000) {
        return clock
    }

    return `${clock}:${two(date.getSeconds())}`
}
