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

/** The steps an axis can use, from seconds to a month. */
const AXIS_STEPS = [
    1000, 2000, 5000, 10000, 15000, 30000,
    60 * 1000, 2 * 60 * 1000, 5 * 60 * 1000, 10 * 60 * 1000, 15 * 60 * 1000, 30 * 60 * 1000,
    3600 * 1000, 3 * 3600 * 1000, 6 * 3600 * 1000, 12 * 3600 * 1000,
    24 * 3600 * 1000, 2 * 24 * 3600 * 1000, 7 * 24 * 3600 * 1000,
    14 * 24 * 3600 * 1000, 30 * 24 * 3600 * 1000,
    // year scale: without these a multi-year span falls through to the 30
    // day step and the axis drowns in labels
    90 * 24 * 3600 * 1000, 180 * 24 * 3600 * 1000,
    365 * 24 * 3600 * 1000, 2 * 365 * 24 * 3600 * 1000,
    5 * 365 * 24 * 3600 * 1000, 10 * 365 * 24 * 3600 * 1000,
]

export type AxisTick = {
    ts: number
    /** Where the tick sits, 0..1 across the chart. */
    fraction: number
    label: string
}

/**
 * Picks the axis granularity for a time range and a width.
 *
 * The axis should read like a clock, not like a measurement: round steps only,
 * as many as fit without the labels touching.
 */
export const axisStep = (spanMs: number, widthPx: number, minPxPerTick = 84): number => {
    if (spanMs <= 0) {
        return AXIS_STEPS[AXIS_STEPS.length - 1]
    }

    const maxTicks = Math.max(2, Math.floor(widthPx / minPxPerTick))

    for (const step of AXIS_STEPS) {
        if (spanMs / step <= maxTicks) {
            return step
        }
    }

    return AXIS_STEPS[AXIS_STEPS.length - 1]
}

const TWO = (value: number): string => String(value).padStart(2, "0")

/** Midnight before `ts`, in the viewer's timezone. */
const startOfLocalDay = (ts: number): number => {
    const date = new Date(ts)
    date.setHours(0, 0, 0, 0)

    return date.getTime()
}

/** A tick label: as much date as the step needs, never more. */
export const axisTickLabel = (ts: number, stepMs: number): string => {
    const date = new Date(ts)
    const day = date.toLocaleDateString(undefined, { month: "short", day: "2-digit" })
    const clock = `${TWO(date.getHours())}:${TWO(date.getMinutes())}`

    if (stepMs >= 300 * 24 * 3600 * 1000) {
        return date.toLocaleDateString(undefined, { year: "numeric" })
    }

    if (stepMs >= 28 * 24 * 3600 * 1000) {
        return date.toLocaleDateString(undefined, { month: "short", year: "numeric" })
    }

    if (stepMs >= 24 * 3600 * 1000) {
        return day
    }

    // a midnight tick between hour ticks is the day boundary: name the day
    if (stepMs >= 3600 * 1000 && date.getHours() === 0 && date.getMinutes() === 0) {
        return day
    }

    if (stepMs < 60 * 1000) {
        return `${clock}:${TWO(date.getSeconds())}`
    }

    return clock
}

/**
 * The checkpoints along the chart's time axis.
 *
 * They are aligned to round times (the top of the hour, midnight) rather than to
 * the range's ends, which is what makes them usable for navigation: "Nov 3 14:00"
 * is a place, "Nov 3 14:07" is a leftover of where the window happened to start.
 */
export const axisTicks = (firstTs: number, lastTs: number, widthPx: number): AxisTick[] => {
    const span = lastTs - firstTs
    if (span <= 0 || !Number.isFinite(span)) {
        return []
    }

    const step = axisStep(span, widthPx, 84)
    const ticks: AxisTick[] = []

    // Hours and days have to line up with the clock on the wall. Aligning to the
    // epoch would put "03:30" on the axis in a half hour timezone.
    const base = step >= 3600 * 1000 ? startOfLocalDay(firstTs) : 0
    const first = base + Math.ceil((firstTs - base) / step) * step

    // day steps follow the calendar, not 86,400,000 ms (DST exists), and
    // year steps follow the calendar year (leap days exist)
    const advance = (ts: number): number => {
        if (step < 24 * 3600 * 1000) {
            return ts + step
        }

        const next = new Date(ts)
        if (step >= 365 * 24 * 3600 * 1000) {
            next.setFullYear(next.getFullYear() + Math.round(step / (365 * 24 * 3600 * 1000)))
        } else {
            next.setDate(next.getDate() + Math.round(step / (24 * 3600 * 1000)))
        }

        return next.getTime()
    }

    for (let ts = first; ts <= lastTs; ts = advance(ts)) {
        ticks.push({
            ts,
            fraction: (ts - firstTs) / span,
            label: axisTickLabel(ts, step),
        })
    }

    return ticks
}

/**
 * How many records fall inside a time range, from the chart's own buckets.
 *
 * The chart's bars cover a wider range than the selection (they include the
 * context on either side), so the count of the *window* has to be taken from the
 * buckets inside it rather than from the bars' total.
 */
export const bucketCountInRange = (
    counts: number[],
    firstTs: number,
    bucketMs: number,
    fromMs: number,
    toMs: number,
): number => {
    if (counts.length === 0 || bucketMs <= 0) {
        return 0
    }

    let total = 0
    counts.forEach((count, index) => {
        const centre = firstTs + (index + 0.5) * bucketMs
        if (centre >= fromMs && centre <= toMs) {
            total += count
        }
    })

    return total
}

/** Colours for the stacked series, in the order the groups arrive. */
export const GROUP_COLORS = [
    "#5b8def",
    "#f2994a",
    "#6fcf97",
    "#bb6bd9",
    "#f2c94c",
    "#56ccf2",
    "#eb5757",
    "#9b51e0",
    "#27ae60",
    "#f765a3",
    "#8d6e63",
    "#bdbdbd",
]

export const groupColor = (index: number): string => GROUP_COLORS[index % GROUP_COLORS.length]

export type StackSegment = {
    value: string
    count: number
    height: number
    color: string
}

/**
 * The pieces of one bar, bottom first.
 *
 * The bar's own height is square-root scaled so a single burst cannot flatten
 * the rest of the chart; inside the bar the values keep their true proportions,
 * or the stack would misrepresent the mix it exists to show.
 */
export const stackSegments = (
    groups: { value: string, counts: number[] }[],
    index: number,
    barHeight: number,
): StackSegment[] => {
    const parts = groups
        .map((group, order) => ({ value: group.value, count: group.counts[index] ?? 0, order }))
        .filter(part => part.count > 0)

    const total = parts.reduce((sum, part) => sum + part.count, 0)
    if (total === 0 || barHeight <= 0) {
        return []
    }

    return parts.map(part => ({
        value: part.value,
        count: part.count,
        height: Math.max(1, (part.count / total) * barHeight),
        color: groupColor(part.order),
    }))
}

/** "scanned 1,446 in 18 ms" — sub-second work reads better in milliseconds. */
export const formatDuration = (ms: number): string => {
    if (!Number.isFinite(ms) || ms < 0) {
        return "0 ms"
    }
    if (ms < 1000) {
        return `${Math.round(ms)} ms`
    }

    return `${(ms / 1000).toFixed(2)} s`
}

/** How tall the chart may be, in pixels. */
export const CHART_MIN_HEIGHT = 60
export const CHART_MAX_HEIGHT = 420

/** Height of the axis and the grips under the bars, in pixels. */
export const CHART_FURNITURE_HEIGHT = 36

export const clampChartHeight = (height: number): number => {
    if (!Number.isFinite(height)) {
        return CHART_MIN_HEIGHT
    }

    return Math.min(CHART_MAX_HEIGHT, Math.max(CHART_MIN_HEIGHT, Math.round(height)))
}

/** The bars get the chart's height minus the axis and the gaps under it. */
export const chartBarHeight = (height: number): number =>
    Math.max(16, clampChartHeight(height) - CHART_FURNITURE_HEIGHT)
