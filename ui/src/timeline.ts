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
