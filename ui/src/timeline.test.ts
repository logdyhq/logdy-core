import { describe, expect, it } from "vitest"

import {
    MAX_HISTOGRAM_BUCKETS,
    MIN_HISTOGRAM_BUCKETS,
    barHeights,
    bucketLabel,
    bucketsForWidth,
    dragToRange,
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

    it("turns a drag into a whole-second range in order", () => {
        const first = 1700000000000
        const last = first + 100_000

        const forward = dragToRange(0.2, 0.6, first, last)
        const backward = dragToRange(0.6, 0.2, first, last)

        expect(forward).toEqual(backward)
        expect(forward.from).toBe(Math.floor((first + 20_000) / 1000))
        expect(forward.to).toBe(Math.ceil((first + 60_000) / 1000))
    })

    it("never produces an empty range from a sloppy click", () => {
        const first = 1700000000000
        const last = first + 100_000

        const range = dragToRange(0.5, 0.5, first, last)

        expect(range.to).toBeGreaterThan(range.from)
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
