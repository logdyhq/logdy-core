import { describe, expect, it } from "vitest"

import {
    CHART_MAX_HEIGHT,
    CHART_MIN_HEIGHT,
    MAX_HISTOGRAM_BUCKETS,
    chartBarHeight,
    clampChartHeight,
    axisStep,
    axisTickLabel,
    axisTicks,
    bucketCountInRange,
    formatDuration,
    stackSegments,
    formatBucketRange,
    formatTimelineEdge,
    viewRangeOf,
    MIN_HISTOGRAM_BUCKETS,
    barHeights,
    bucketLabel,
    bucketsForWidth,
    fractionToTs,
    tsToFraction,
} from "./timeline"

describe("timeline maths", () => {
    it("maps timestamps onto the chart and back", () => {
        const first = 1700000000000
        const last = first + 100_000

        expect(tsToFraction(first, first, last)).toBe(0)
        expect(tsToFraction(last, first, last)).toBe(1)
        expect(tsToFraction(first + 50_000, first, last)).toBeCloseTo(0.5)

        expect(fractionToTs(0, first, last)).toBe(first)
        expect(fractionToTs(1, first, last)).toBe(last)
        expect(fractionToTs(0.25, first, last)).toBe(first + 25_000)
    })

    it("clamps a position outside the chart", () => {
        const first = 1700000000000
        const last = first + 1000

        expect(tsToFraction(first - 5000, first, last)).toBe(0)
        expect(tsToFraction(last + 5000, first, last)).toBe(1)
        expect(fractionToTs(-1, first, last)).toBe(first)
        expect(fractionToTs(2, first, last)).toBe(last)
    })

    it("scales bars to the tallest bucket with a one pixel floor", () => {
        const heights = barHeights([0, 1, 10, 5], 40)

        expect(heights[0]).toBe(0)
        expect(heights[2]).toBe(40)
        // square root keeps a quarter of the peak visible instead of a sliver
        expect(heights[1]).toBeGreaterThan(10)
        expect(heights[1]).toBeLessThan(heights[3])
        expect(heights[3]).toBeLessThan(heights[2])
    })

    it("gives zero width to empty buckets and a floor to tiny ones", () => {
        expect(barHeights([0, 0], 40)).toEqual([0, 0])
        expect(barHeights([], 40)).toEqual([])
        expect(barHeights([1], 40)).toEqual([40])
        expect(barHeights([1, 1000], 40)[0]).toBeGreaterThanOrEqual(1)
    })

    it("labels a bucket with its start time", () => {
        const label = bucketLabel(0, 1700000000000, 1000)

        expect(label).toMatch(/\d{1,2}:\d{2}:\d{2}/)
    })
})

describe("bucket count", () => {
    it("follows the width of the chart", () => {
        expect(bucketsForWidth(1440)).toBe(180)
        expect(bucketsForWidth(800)).toBe(100)
    })

    it("stays readable on a narrow chart", () => {
        expect(bucketsForWidth(80)).toBe(MIN_HISTOGRAM_BUCKETS)
        expect(bucketsForWidth(0)).toBe(MIN_HISTOGRAM_BUCKETS)
    })

    it("caps very wide charts", () => {
        expect(bucketsForWidth(5000)).toBe(MAX_HISTOGRAM_BUCKETS)
    })

    it("honours an explicit choice", () => {
        expect(bucketsForWidth(1440, 30)).toBe(30)
        expect(bucketsForWidth(200, 250)).toBe(250)
    })

    it("clamps an explicit choice to what is drawable", () => {
        expect(bucketsForWidth(1440, 5)).toBe(MIN_HISTOGRAM_BUCKETS)
        expect(bucketsForWidth(1440, 10_000)).toBe(MAX_HISTOGRAM_BUCKETS)
    })
})

describe("the zoom range a drag selects", () => {
    const first = 1700000000000
    const last = first + 100_000

    it("is the view in milliseconds, in order either way", () => {
        const forward = viewRangeOf({ from: 0.2, to: 0.6 }, first, last)
        const backward = viewRangeOf({ from: 0.6, to: 0.2 }, first, last)

        expect(forward).toEqual(backward)
        expect(forward.from).toBe(first + 20_000)
        expect(forward.to).toBe(first + 60_000)
    })

    it("never returns an empty range", () => {
        const range = viewRangeOf({ from: 0.5, to: 0.5 }, first, last)

        expect(range.to).toBeGreaterThan(range.from)
    })

    it("keeps the end inside the charted range", () => {
        const range = viewRangeOf({ from: 0.5, to: 1 }, first, last)

        expect(range.to).toBeLessThanOrEqual(last)
    })
})

describe("bucket tooltips", () => {
    const first = Date.UTC(2026, 9, 1, 12, 0, 0)

    it("shows a time of day for second wide buckets", () => {
        expect(formatBucketRange(1, first, 1000)).toMatch(/\d{1,2}:\d{2}:\d{2} – \d{1,2}:\d{2}:\d{2}/)
    })

    it("shows a day and a clock for hour wide buckets", () => {
        const label = formatBucketRange(0, first, 3600 * 1000)

        expect(label).toMatch(/ – /)
        expect(label.split(" – ")[0]).toMatch(/\d{1,2}:\d{2}/)
    })

    it("shows dates for day wide buckets", () => {
        const label = formatBucketRange(0, first, 24 * 3600 * 1000)

        expect(label).toMatch(/ – /)
        expect(label).not.toMatch(/\d{1,2}:\d{2}:\d{2}/)
    })
})

describe("drag edge labels", () => {
    const ts = Date.UTC(2026, 9, 18, 12, 30, 45)

    it("names the day when the selection spans days", () => {
        expect(formatTimelineEdge(ts, 3 * 24 * 3600 * 1000)).toMatch(/\d{1,2}:\d{2}/)
        expect(formatTimelineEdge(ts, 3 * 24 * 3600 * 1000).split(" ").length).toBeGreaterThan(1)
    })

    it("shows the clock for selections over half an hour", () => {
        const label = formatTimelineEdge(ts, 45 * 60 * 1000)

        expect(label).toMatch(/^\d{1,2}:\d{2}$/)
    })

    it("shows seconds for short selections", () => {
        expect(formatTimelineEdge(ts, 30 * 1000)).toMatch(/^\d{1,2}:\d{2}:\d{2}$/)
        expect(formatTimelineEdge(ts, 5 * 60 * 1000)).toMatch(/^\d{1,2}:\d{2}:\d{2}$/)
    })
})

describe("time axis", () => {
    const HOUR = 3600 * 1000
    const DAY = 24 * HOUR

    it("spreads ticks over a two month window", () => {
        const first = Date.UTC(2026, 9, 1)
        const ticks = axisTicks(first, first + 60 * DAY, 1200)

        expect(ticks.length).toBeGreaterThanOrEqual(4)
        expect(ticks.length).toBeLessThanOrEqual(10)
        expect(ticks.every(tick => tick.ts >= first && tick.ts <= first + 60 * DAY)).toBe(true)
        // days, not hours: labels carry a month name
        expect(ticks[1].label).toMatch(/[A-Za-z]{3}/)
    })

    it("switches to hours and minutes when zoomed in", () => {
        const first = Date.UTC(2026, 9, 1, 12)
        const ticks = axisTicks(first, first + 2 * HOUR, 1200)

        expect(ticks.length).toBeGreaterThanOrEqual(3)
        expect(ticks.every(tick => /^\d{2}:\d{2}$/.test(tick.label))).toBe(true)
    })

    it("shows seconds for a very short window", () => {
        const first = Date.UTC(2026, 9, 1, 12)
        const ticks = axisTicks(first, first + 60 * 1000, 1200)

        expect(ticks.length).toBeGreaterThanOrEqual(3)
        expect(ticks.every(tick => /^\d{2}:\d{2}:\d{2}$/.test(tick.label))).toBe(true)
    })

    it("aligns ticks to round times", () => {
        const first = Date.UTC(2026, 9, 1, 12, 7, 33)
        const step = axisStep(2 * HOUR, 1200)

        for (const tick of axisTicks(first, first + 2 * HOUR, 1200)) {
            expect(tick.ts % step).toBe(0)
        }
    })

    it("fits the ticks to the width", () => {
        const first = Date.UTC(2026, 9, 1)
        const wide = axisTicks(first, first + 30 * DAY, 1600)
        const narrow = axisTicks(first, first + 30 * DAY, 400)

        expect(narrow.length).toBeLessThan(wide.length)
        expect(narrow.length).toBeGreaterThanOrEqual(2)
    })

    it("returns nothing for an empty range", () => {
        expect(axisTicks(1000, 1000, 1200)).toEqual([])
    })

    it("names the day at midnight between hour ticks", () => {
        // local midnight: the axis follows the clock on the wall
        const midnight = new Date(2026, 9, 2, 0, 0, 0).getTime()

        expect(axisTickLabel(midnight, HOUR)).not.toMatch(/^00:00$/)
        expect(axisTickLabel(midnight + HOUR, HOUR)).toBe("01:00")
    })
})

describe("counting a range from the buckets", () => {
    // four buckets of 10s, one record each: 0-10s, 10-20s, 20-30s, 30-40s
    const counts = [1, 1, 1, 1]
    const first = 0
    const bucketMs = 10_000

    it("counts the buckets inside the range", () => {
        expect(bucketCountInRange(counts, first, bucketMs, 5_000, 25_000)).toBe(3)
        expect(bucketCountInRange(counts, first, bucketMs, 0, 40_000)).toBe(4)
    })

    it("ignores buckets outside it", () => {
        expect(bucketCountInRange(counts, first, bucketMs, 12_000, 18_000)).toBe(1)
        expect(bucketCountInRange(counts, first, bucketMs, 100_000, 200_000)).toBe(0)
    })

    it("is zero without buckets", () => {
        expect(bucketCountInRange([], first, bucketMs, 0, 40_000)).toBe(0)
        expect(bucketCountInRange(counts, first, 0, 0, 40_000)).toBe(0)
    })
})

describe("stacked bars", () => {
    const groups = [
        { value: "GET", counts: [3, 0] },
        { value: "POST", counts: [1, 2] },
    ]

    it("splits the bar in proportion to the values", () => {
        const segments = stackSegments(groups, 0, 40)

        expect(segments.map(segment => segment.value)).toEqual(["GET", "POST"])
        expect(segments.map(segment => segment.count)).toEqual([3, 1])
        // proportions held inside the bar
        expect(segments[0].height).toBeCloseTo(30, 5)
        expect(segments[1].height).toBeCloseTo(10, 5)
    })

    it("keeps a value visible when it is tiny next to another", () => {
        const segments = stackSegments([{ value: "big", counts: [999] }, { value: "tiny", counts: [1] }], 0, 20)

        expect(segments[1].height).toBeGreaterThanOrEqual(1)
    })

    it("draws nothing for an empty bucket", () => {
        expect(stackSegments(groups, 1, 0)).toEqual([])
        expect(stackSegments([], 0, 20)).toEqual([])
    })

    it("gives each value its own colour, stable across bars", () => {
        const first = stackSegments(groups, 0, 40)
        const later = stackSegments(groups, 1, 40)

        expect(first[0].color).not.toBe(first[1].color)

        // the same series keeps its colour from bar to bar, even where another
        // value is missing from the stack
        const colourOf = (segments: typeof first, value: string) =>
            segments.find(segment => segment.value === value)?.color

        expect(colourOf(first, "POST")).toBe(colourOf(later, "POST"))
        expect(colourOf(first, "GET")).toBe("#5b8def")
    })
})

describe("formatting a duration", () => {
    it("uses milliseconds below a second", () => {
        expect(formatDuration(18)).toBe("18 ms")
        expect(formatDuration(0.4)).toBe("0 ms")
        expect(formatDuration(999)).toBe("999 ms")
    })

    it("falls back to seconds for slow reads", () => {
        expect(formatDuration(1500)).toBe("1.50 s")
    })
})

describe("the chart's height", () => {
    it("clamps what the drag asks for", () => {
        expect(clampChartHeight(10)).toBe(CHART_MIN_HEIGHT)
        expect(clampChartHeight(900)).toBe(CHART_MAX_HEIGHT)
        expect(clampChartHeight(140)).toBe(140)
        expect(clampChartHeight(Number.NaN)).toBe(CHART_MIN_HEIGHT)
    })

    it("leaves the axis room inside the box", () => {
        expect(chartBarHeight(80)).toBe(44)
        expect(chartBarHeight(200)).toBe(164)
        // never so short that a bar is invisible
        expect(chartBarHeight(CHART_MIN_HEIGHT)).toBeGreaterThanOrEqual(16)
    })
})

describe("axis granularity", () => {
    it("keeps a multi-year span readable with year labels and few ticks", () => {
        const span = 10 * 365 * 24 * 3600 * 1000
        const now = Date.now()
        const ticks = axisTicks(now - span, now, 1200)

        expect(ticks.length).toBeGreaterThan(1)
        expect(ticks.length).toBeLessThanOrEqual(Math.floor(1200 / 84))
        for (const tick of ticks) {
            expect(tick.label).toMatch(/^\d{4}$/)
        }
    })

    it("labels months with their year once steps pass a month", () => {
        const span = 400 * 24 * 3600 * 1000
        const now = Date.now()
        const ticks = axisTicks(now - span, now, 1200)

        expect(ticks.length).toBeGreaterThan(1)
        for (const tick of ticks) {
            expect(tick.label).toMatch(/[A-Za-z]{3}.*\d{4}/)
        }
    })

    it("still shows the day for day-level spans", () => {
        const span = 3 * 24 * 3600 * 1000
        const now = Date.now()
        const ticks = axisTicks(now - span, now, 1200)

        expect(ticks.length).toBeGreaterThan(1)
        for (const tick of ticks) {
            expect(tick.label).not.toMatch(/^\d{4}$/)
        }
    })

    it("steps up past months instead of falling through to 30 days", () => {
        const fiveYears = 5 * 365 * 24 * 3600 * 1000
        // 180-day steps give ~10 ticks over five years; the old ladder capped
        // at 30 days and drowned the axis
        expect(axisStep(fiveYears, 1200)).toBeGreaterThanOrEqual(90 * 24 * 3600 * 1000)
    })
})
