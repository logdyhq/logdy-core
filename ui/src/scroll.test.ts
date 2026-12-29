import { describe, expect, it } from "vitest"

import { anchoredScrollTop, displayShift, visibleTimeRange } from "./scroll"

const ROW = 20

describe("anchoredScrollTop", () => {
    it("desc: rows added at the top move the scroll, rows added at the bottom do not", () => {
        expect(anchoredScrollTop(500, { added: 10, addedAt: "top", dropped: 0, droppedAt: null }, "desc", ROW)).toBe(700)
        expect(anchoredScrollTop(500, { added: 10, addedAt: "bottom", dropped: 0, droppedAt: null }, "desc", ROW)).toBe(500)
    })

    it("asc (oldest on top): a page of older rows appended by the store lands on top", () => {
        // loadOlder appends at the store's bottom (the newest-first order); the
        // asc display shows that at the top, so the viewport must follow
        expect(anchoredScrollTop(500, { added: 10, addedAt: "bottom", dropped: 0, droppedAt: null }, "asc", ROW)).toBe(700)
        // loadNewer prepends in the store = the display bottom: the reader stays put
        expect(anchoredScrollTop(500, { added: 10, addedAt: "top", dropped: 0, droppedAt: null }, "asc", ROW)).toBe(500)
    })

    it("trims at the display top pull the scroll back, never below zero", () => {
        // desc: the store drops from its top = the display top
        expect(anchoredScrollTop(500, { added: 0, addedAt: "top", dropped: 5, droppedAt: "top" }, "desc", ROW)).toBe(400)
        // asc: the store drops from its top = the display bottom: no scroll change
        expect(anchoredScrollTop(500, { added: 0, addedAt: "top", dropped: 5, droppedAt: "top" }, "asc", ROW)).toBe(500)
        // asc: a drop at the store's bottom is a drop at the display top
        expect(anchoredScrollTop(500, { added: 0, addedAt: "top", dropped: 5, droppedAt: "bottom" }, "asc", ROW)).toBe(400)
        expect(anchoredScrollTop(30, { added: 0, addedAt: "top", dropped: 5, droppedAt: "bottom" }, "asc", ROW)).toBe(0)
    })

    it("a load that does not touch an edge leaves the scroll alone", () => {
        const shift = { added: 0, addedAt: "top" as const, dropped: 0, droppedAt: null }
        expect(anchoredScrollTop(321, shift, "asc", ROW)).toBe(321)
        expect(anchoredScrollTop(321, shift, undefined, ROW)).toBe(321)
        expect(anchoredScrollTop(321, shift, "desc", ROW)).toBe(321)
    })
})

describe("displayShift", () => {
    it("desc: new rows at the top push the old ones down", () => {
        // internal order is newest first, which is the display order here
        expect(displayShift(["A", "B", "C"], ["N", "A", "B"], true)).toBe(1)
        expect(displayShift(["A", "B", "C"], ["N", "M", "A", "B"], true)).toBe(2)
    })

    it("asc: the same refresh pushes the old rows up (the display is reversed)", () => {
        // internal [C,B,A] displays as A,B,C; after the refresh internal [N,C,B]
        // displays as B,C,N: A is gone, B moved from 1 to 0
        expect(displayShift(["C", "B", "A"], ["N", "C", "B"], false)).toBe(-1)
        // an older page appended at the store's bottom (display top)
        expect(displayShift(["C", "B", "A"], ["C", "B", "A", "O"], false)).toBe(1)
    })

    it("is null when the two pages share nothing (a new query or a jump)", () => {
        expect(displayShift(["A", "B"], ["X", "Y"], true)).toBeNull()
        expect(displayShift(["A", "B"], ["X", "Y"], false)).toBeNull()
        expect(displayShift([], ["A"], true)).toBeNull()
        expect(displayShift(["A"], [], true)).toBeNull()
    })

    it("zero when the page is the same rows", () => {
        expect(displayShift(["A", "B"], ["A", "B"], true)).toBe(0)
        expect(displayShift(["B", "A"], ["B", "A"], false)).toBe(0)
    })
})

describe("visibleTimeRange", () => {
    it("is the earliest and the latest timestamp on screen", () => {
        expect(visibleTimeRange([500, 100, 300])).toEqual({ from: 100, to: 500 })
        expect(visibleTimeRange([1700000000000])).toEqual({ from: 1700000000000, to: 1700000000000 })
    })

    it("ignores rows without a timestamp", () => {
        expect(visibleTimeRange([0, 100, 0, 500])).toEqual({ from: 100, to: 500 })
        expect(visibleTimeRange([0, 0])).toBeNull()
        expect(visibleTimeRange([])).toBeNull()
    })

    it("keeps a hole between rows in the span: it is where the rows are", () => {
        // the buffer is ordered by seq, not time: a screen can hold rows an
        // hour apart — the mark covers the two stretches it actually shows
        const early = 1000
        const late = 3600 * 1000
        expect(visibleTimeRange([early, late])).toEqual({ from: early, to: late })
    })
})
