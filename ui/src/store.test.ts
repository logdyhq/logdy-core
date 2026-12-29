// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vitest"
import { createPinia, setActivePinia } from "pinia"
import { nextTick } from "vue"

import { useMainStore } from "./store"
import { QueryError, type DataSource, type RecordsPage, type RecordsQuery, FacetsPage } from "./data"
import type { Message } from "./types"

const message = (seq: number, overrides: Partial<Message> = {}): Message => ({
    id: `m${seq}`,
    seq,
    log_type: 1,
    content: JSON.stringify({ level: seq % 2 === 0 ? "error" : "info", n: seq }),
    json_content: { level: seq % 2 === 0 ? "error" : "info", n: seq },
    is_json: true,
    ts: 1700000000000 + seq,
    ...overrides,
})

const page = (overrides: Partial<RecordsPage> = {}): RecordsPage => ({
    items: [message(3), message(2), message(1)],
    facets: {
        Level: [
            { value: "error", count: 2 },
            { value: "info", count: 1 },
        ],
    },
    facetRecords: 3,
    firstSeq: 1,
    lastSeq: 3,
    hasMoreBefore: true,
    hasMoreAfter: false,
    scanned: 3,
    truncated: false,
    ...overrides,
})

const fakeSource = (
    fetcher: (query: RecordsQuery) => Promise<RecordsPage>,
    histogramRange: { firstTs: number, lastTs: number } = { firstTs: 1600000000000, lastTs: 1900000000000 },
) => {
    const calls: RecordsQuery[] = []
    const source: DataSource = {
        fetchPage: vi.fn(async (query: RecordsQuery) => {
            calls.push(query)
            return fetcher(query)
        }),
        fetchHistogram: vi.fn(async () => ({
            ...histogramRange,
            bucketMs: 1000,
            counts: [1, 1, 1],
            matched: 3,
            scanned: 3,
            truncated: false,
            group: "",
            groups: [],
        })),
        fetchFacets: vi.fn(async () => ({
            facets: {
                Level: [
                    { value: "error", count: 2 },
                    { value: "info", count: 1 },
                ],
            },
            facetRecords: 3,
            scanned: 3,
            elapsedMs: 1,
        })),
        fetchScanStatus: vi.fn(async () => ({})),
        fetchBufferStats: vi.fn(async () => ({ records: 0, bytes: 0, records_limit: 0, bytes_limit: 0, dropped_total: 0 })),
        latestSeq: vi.fn(async () => 3),
    }

    return { source, calls }
}

let store: ReturnType<typeof useMainStore>

beforeEach(() => {
    setActivePinia(createPinia())
    store = useMainStore()
})

describe("page based view", () => {
    it("builds rows from the page the backend returned", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)

        await store.loadPage()

        expect(store.rows.map(row => row.msg.seq)).toEqual([3, 2, 1])
        expect(store.rows[0].id).toBe("m3")
        expect(store.following).toBe(true)
    })

    it("takes the facet sidebar from the backend counts", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)

        await store.loadPage()

        expect(store.facets.Level.items).toEqual([
            { label: "error", count: 2, selected: false },
            { label: "info", count: 1, selected: false },
        ])
    })

    it("sends the query, the scan budget and the limit", async () => {
        const { source, calls } = fakeSource(async () => page())
        store.setDataSource(source)

        store.searchbar = 'level == "error"'
        await nextTick()
        await store.loadPage()

        expect(calls[0].query).toBe('level == "error"')
        expect(calls[0].descending).toBe(true)
        expect(calls[0].scan).toBeGreaterThan(0)
        expect(calls[0].limit).toBeGreaterThan(0)
    })

    it("sends the timeframe as time bounds, not as query terms", async () => {
        const { source, calls } = fakeSource(async () => page())
        store.setDataSource(source)

        store.datepicker = { from: 1700000000, to: 1700000100 }
        await store.loadPage()

        // a timeframe is a window: it rides as bounds the engine applies
        // with a comparison, so a zoom never pays for query evaluation over
        // records outside it
        expect(calls[0].query).toBe("")
        expect(calls[0].timeFrom).toBe(1700000000000)
        expect(calls[0].timeTo).toBe(1700000100000)
    })

    it("keeps the user query pure while the timeframe rides as bounds", async () => {
        const { source, calls } = fakeSource(async () => page())
        store.setDataSource(source)

        store.searchbar = 'level == "error"'
        await nextTick()
        store.datepicker = { from: 1700000000, to: 0 }
        await store.loadPage()

        expect(calls[0].query).toBe('level == "error"')
        expect(calls[0].timeFrom).toBe(1700000000000)
        expect(calls[0].timeTo).toBeUndefined()
    })

    it("clears the timeframe back to the whole buffer", async () => {
        const { source, calls } = fakeSource(async () => page())
        store.setDataSource(source)

        store.datepicker = { from: 1700000000, to: 0 }
        store.clearTimeframe()
        await store.loadPage()

        expect(calls[0].query).toBe("")
        expect(store.timeframeActive).toBe(false)
        expect(store.datepickerLabel).toBe("All time")
    })

    it("shows the backend's error instead of an empty table", async () => {
        const { source } = fakeSource(async () => {
            throw new QueryError("parsing errors: [unexpected token]", "parse")
        })
        store.setDataSource(source)

        await store.loadPage()

        expect(store.searchbarValid).toContain("parsing errors")
        expect(store.displayRows).toHaveLength(0)
    })

    it("reports a failed read without blaming the query", async () => {
        const { source } = fakeSource(async () => {
            throw new Error("records request failed with 500")
        })
        store.setDataSource(source)

        await store.loadPage()

        expect(store.viewError).toContain("500")
        expect(store.searchbarValid).toBe("")
    })

    it("appends the previous page when loading older records", async () => {
        const { source, calls } = fakeSource(async query => {
            if (query.beforeSeq !== undefined) {
                return page({ items: [message(2), message(1)], hasMoreBefore: false })
            }
            return page({ items: [message(5), message(4), message(3)] })
        })
        store.setDataSource(source)

        await store.loadPage()
        await store.loadOlder()

        expect(calls[1].beforeSeq).toBe(3)
        expect(store.rows.map(row => row.msg.seq)).toEqual([5, 4, 3, 2, 1])
        expect(store.following).toBe(false)
    })

    it("does not page older when the backend says there is nothing before", async () => {
        const { source, calls } = fakeSource(async () => page({ hasMoreBefore: false }))
        store.setDataSource(source)

        await store.loadPage()
        await store.loadOlder()

        expect(calls).toHaveLength(1)
    })

    it("passes selected facets to the backend and keeps them selected", async () => {
        const { source, calls } = fakeSource(async () => page())
        store.setDataSource(source)

        await store.loadPage()

        store.facets.Level.items[0].selected = true
        await store.loadPage()

        expect(calls[1].facets).toEqual({ Level: ["error"] })
        expect(store.facets.Level.items[0].selected).toBe(true)
    })

    it("refreshes on new data while following", async () => {
        vi.useFakeTimers()

        const { source, calls } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.markNewData()
        store.markNewData() // throttled into one refresh
        await vi.advanceTimersByTimeAsync(600)

        expect(calls).toHaveLength(2)
        vi.useRealTimers()
    })

    it("reports how far a refresh moved the rows the reader is looking at", async () => {
        vi.useFakeTimers()

        // the default display is oldest-on-top: the page [m3,m2,m1] shows as
        // m1,m2,m3; a refresh that brings m5,m4 drops m1 and shifts the rest up
        const { source } = fakeSource(async query => {
            if (query.afterSeq !== undefined) {
                return page()
            }
            return calls++ === 0
                ? page()
                : page({ items: [message(5), message(4), message(3), message(2)], firstSeq: 2, lastSeq: 5 })
        })
        let calls = 0
        store.setDataSource(source)
        await store.loadPage()
        expect(store.replaceShift).toBeNull()

        store.markNewData()
        await vi.advanceTimersByTimeAsync(600)

        expect(store.replaceShift).toBe(-1)
        store.clearReplaceShift()
        expect(store.replaceShift).toBeNull()
        vi.useRealTimers()
    })

    it("a refresh waits for a page that is being read", async () => {
        vi.useFakeTimers()

        // the older page takes a moment: a refresh landing meanwhile must not
        // replace the window the reader is paging into
        let release: (() => void) | null = null
        const { source, calls } = fakeSource(async query => {
            if (query.beforeSeq !== undefined) {
                await new Promise<void>(resolve => { release = resolve })
                return page({ items: [message(2), message(1)], hasMoreBefore: false })
            }
            return page()
        })
        store.setDataSource(source)
        await store.loadPage()

        const older = store.loadOlder()
        store.markNewData()
        await vi.advanceTimersByTimeAsync(600)
        // the refresh did not fire while the page was in flight
        expect(calls.filter(call => call.beforeSeq === undefined)).toHaveLength(1)

        release!()
        await older
        await vi.advanceTimersByTimeAsync(800)
        // the reader paged away: the follow is off, no replace load follows
        expect(calls.filter(call => call.beforeSeq === undefined)).toHaveLength(1)
        vi.useRealTimers()
    })

    it("ignores new data once the user scrolled back", async () => {
        vi.useFakeTimers()

        const { source, calls } = fakeSource(async query =>
            query.beforeSeq !== undefined ? page({ items: [message(1)] }) : page(),
        )
        store.setDataSource(source)
        await store.loadPage()
        await store.loadOlder()

        store.markNewData()
        await vi.advanceTimersByTimeAsync(600)

        expect(calls).toHaveLength(2)
        vi.useRealTimers()
    })

    it("does nothing without a data source, so demo mode keeps working", async () => {
        await store.loadPage()

        expect(store.rows).toHaveLength(0)
        expect(store.viewError).toBe("")
    })
})

describe("zooming the timeline", () => {
    const histogramQueries = (source: DataSource) =>
        (source.fetchHistogram as ReturnType<typeof vi.fn>).mock.calls.map(call => call[0] as RecordsQuery)

    it("zooms the view to a dragged range without filtering", async () => {
        const { source, calls } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()
        const readsBefore = calls.length

        store.zoomTo({ from: 1700000000000, to: 1700001000000 })

        expect(store.viewRange).toEqual({ from: 1700000000000, to: 1700001000000 })
        // a zoom is a view change: no filter, no row read
        expect(store.datepicker).toEqual({ from: 0, to: 0 })
        expect(calls.length).toBe(readsBefore)

        await vi.waitFor(() => {
            const queries = histogramQueries(source)
            const last = queries[queries.length - 1]

            expect(last.fromTs).toBe(1700000000000)
            expect(last.toTs).toBe(1700001000000)
        })
    })

    it("treats the whole buffer as no zoom at all", async () => {
        const { source } = fakeSource(async () => page(), {
            firstTs: 1700000000000,
            lastTs: 1700000900000,
        })
        store.setDataSource(source)
        await store.loadPage()

        store.zoomTo({ from: 1700000000000, to: 1700000900000 })

        expect(store.viewRange).toBeNull()
        expect(store.zoomedIn).toBe(false)
    })

    it("clamps a zoom to the buffer", async () => {
        const { source } = fakeSource(async () => page(), {
            firstTs: 1700000000000,
            lastTs: 1700000900000,
        })
        store.setDataSource(source)
        await store.loadPage()

        // the range starts before the buffer: the window keeps its span and
        // slides inside the data rather than shrinking
        store.zoomTo({ from: 1699999990000, to: 1700000600000 })

        expect(store.viewRange).toEqual({ from: 1700000000000, to: 1700000610000 })
    })

    it("zooms around the anchor on the wheel", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.zoomTo({ from: 1700001000000, to: 1700009000000 })

        // the pointer sits at a quarter of the view: 1700003000000
        store.zoomAt(1700003000000, 0.5)

        const view = store.viewRange!
        expect(view.to - view.from).toBeCloseTo(4000_000, -3)
        // the anchor keeps its share of the view
        expect((1700003000000 - view.from) / (view.to - view.from)).toBeCloseTo(0.25, 2)
    })

    it("starts the first wheel step from the whole buffer", async () => {
        const { source } = fakeSource(async () => page(), {
            firstTs: 1700000000000,
            lastTs: 1700000900000,
        })
        store.setDataSource(source)
        await store.loadPage()

        store.zoomAt(1700000000000, 0.5)

        expect(store.viewRange).not.toBeNull()
        expect(store.viewRange!.from).toBe(1700000000000)
        // 0.5x the 900s buffer
        expect(store.viewRange!.to - store.viewRange!.from).toBeCloseTo(450_000, -2)
    })

    it("zooms all the way out to the whole buffer", async () => {
        const { source } = fakeSource(async () => page(), {
            firstTs: 1700000000000,
            lastTs: 1700000900000,
        })
        store.setDataSource(source)
        await store.loadPage()

        store.zoomTo({ from: 1700000025000, to: 1700000075000 })
        expect(store.viewRange).not.toBeNull()

        store.zoomAt(1700000045000, 100)

        expect(store.viewRange).toBeNull()
        expect(store.zoomedIn).toBe(false)
    })

    it("keeps the anchor's time still while zooming a deep view", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.zoomTo({ from: 1700000000000, to: 1700004000000 })
        store.zoomAt(1700002000000, 0.25)

        const view = store.viewRange!
        // the pointer's moment stays the same share of the view it had before
        expect((1700002000000 - view.from) / (view.to - view.from)).toBeCloseTo(0.5, 2)
    })

    it("centres the view on the timeframe the chip picks", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.applyTimeframe({ from: 1700000000, to: 1700001000 })

        expect(store.zoomedIn).toBe(true)
        // the view is the timeframe plus half a span of context on each side
        expect(store.viewRange).toEqual({ from: 1699999500000, to: 1700001500000 })
        expect(store.datepicker).toEqual({ from: 1700000000, to: 1700001000 })
    })

    it("reads an open end as now, not as the second after the start", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        const now = Math.floor(Date.now() / 1000)
        store.applyTimeframe({ from: now - 3600, to: 0 })

        const view = store.viewRange!
        // the view covers the hour plus context, not a two-second sliver
        expect(view.to - view.from).toBeGreaterThanOrEqual(3600_000)
        expect(view.to).toBeGreaterThanOrEqual(now * 1000)
    })

    it("re-centres the view when the timeframe moves", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.applyTimeframe({ from: 1700000000, to: 1700001000 })
        store.applyTimeframe({ from: 1700002000, to: 1700003000 })

        // the timeframe is 1000s wide, so the view is 2000s: 500s of context on
        // each side of the new window
        expect(store.viewRange).toEqual({ from: 1700001500000, to: 1700003500000 })
        expect(store.datepicker).toEqual({ from: 1700002000, to: 1700003000 })
    })

    it("keeps the timeframe at about half the view", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.applyTimeframe({ from: 1700000000, to: 1700001000 })

        const view = store.viewRange!
        const selection = (1700001000 - 1700000000) * 1000
        const viewSpan = view.to - view.from

        expect(selection / viewSpan).toBeCloseTo(0.5, 2)
    })

    it("clamps the padding to the buffer", async () => {
        const { source } = fakeSource(async () => page(), {
            firstTs: 1700000000000,
            lastTs: 1700000900000,
        })
        store.setDataSource(source)
        await store.loadPage()

        // take the very start: there is no context before the first record
        store.applyTimeframe({ from: 1700000000, to: 1700000100 })

        expect(store.viewRange!.from).toBe(1700000000000)
    })

    it("brings the rows on screen into the view, keeping the zoom", async () => {
        const { source } = fakeSource(async () => page(), {
            firstTs: 1700000000000,
            lastTs: 1700001000000,
        })
        store.setDataSource(source)
        await store.loadPage()

        // a view at the start of the buffer, the rows are near its end
        store.zoomTo({ from: 1700000000000, to: 1700000200000 })
        store.focusView({ from: 1700000800000, to: 1700000810000 })

        const view = store.viewRange!
        // the zoom's span is kept, the view is centred on the rows
        expect(view.to - view.from).toBeCloseTo(200_000, -3)
        expect(view.from).toBeLessThanOrEqual(1700000800000)
        expect(view.to).toBeGreaterThanOrEqual(1700000810000)
    })

    it("widens the view when the rows are wider than it", async () => {
        const { source } = fakeSource(async () => page(), {
            firstTs: 1700000000000,
            lastTs: 1700001000000,
        })
        store.setDataSource(source)
        await store.loadPage()

        store.zoomTo({ from: 1700000000000, to: 1700000100000 })
        store.focusView({ from: 1700000200000, to: 1700000400000 })

        const view = store.viewRange!
        expect(view.from).toBeLessThanOrEqual(1700000200000)
        expect(view.to).toBeGreaterThanOrEqual(1700000400000)
        expect(view.to - view.from).toBeGreaterThan(200_000)
    })

    it("keeps a whole-buffer overview while the view zooms", async () => {
        const { source } = fakeSource(async () => page(), {
            firstTs: 1700000000000,
            lastTs: 1700001000000,
        })
        store.setDataSource(source)
        await store.loadPage()

        // unzoomed, the chart's own read is the overview
        expect(store.overviewHistogram?.firstTs).toBe(1700000000000)
        expect(store.overviewHistogram?.lastTs).toBe(1700001000000)

        store.zoomTo({ from: 1700000002000, to: 1700000400000 })

        // the zoom asks for its own stretch...
        await vi.waitFor(() => {
            const queries = (source.fetchHistogram as ReturnType<typeof vi.fn>).mock.calls.map(call => call[0] as RecordsQuery)
            expect(queries.some(query => query.fromTs === 1700000002000)).toBe(true)

            // ...and the minimap reads the whole buffer alongside it (the
            // read is throttled, so it may trail the zoom by a moment)
            const last = queries[queries.length - 1]
            expect(last.fromTs).toBeUndefined()
            expect(last.toTs).toBeUndefined()
        }, { timeout: 4000 })

        // the overview still spans the whole buffer
        expect(store.overviewHistogram?.firstTs).toBe(1700000000000)
        expect(store.overviewHistogram?.lastTs).toBe(1700001000000)
    })

    it("focuses a moment without changing the zoom span", async () => {
        const { source } = fakeSource(async () => page(), {
            firstTs: 1700000000000,
            lastTs: 1700001000000,
        })
        store.setDataSource(source)
        await store.loadPage()

        store.zoomTo({ from: 1700000000000, to: 1700000200000 })
        store.focusView({ from: 1700000700000, to: 1700000700000 })

        const view = store.viewRange!
        expect(view.to - view.from).toBeCloseTo(200_000, -3)
        expect((view.from + view.to) / 2).toBeCloseTo(1700000700000, -3)
    })

    /** A source whose histogram reports the window it was asked for. */
    const viewSource = () => {
        const { source } = fakeSource(async () => page(), {
            firstTs: 1700000000000,
            lastTs: 1700001000000,
        })
        ;(source.fetchHistogram as ReturnType<typeof vi.fn>).mockImplementation(async (query: RecordsQuery) => ({
            firstTs: query.fromTs ?? 1700000000000,
            lastTs: query.toTs ?? 1700001000000,
            bucketMs: 1000,
            counts: [1, 1, 1],
            matched: 3,
            scanned: 3,
            truncated: false,
            group: "",
            groups: [],
        }))

        return source
    }

    it("slides the view along when the rows cross its edge", async () => {
        const source = viewSource()
        store.setDataSource(source)
        await store.loadPage()

        store.zoomTo({ from: 1700000200000, to: 1700000400000 })
        await vi.waitFor(() => expect(store.histogram?.firstTs).toBe(1700000200000))

        // the rows are on the chart, then they scroll past its left edge
        store.followRows({ from: 1700000250000, to: 1700000260000 })
        store.followRows({ from: 1700000190000, to: 1700000199000 })

        const view = store.viewRange!
        // the view slid along, keeping its span, one band-width ahead of the rows
        expect(view.to - view.from).toBeCloseTo(200_000, -3)
        expect(view.from).toBe(1700000181000)
        expect(view.to).toBe(1700000381000)
    })

    it("leaves the chart alone while the rows are on it", async () => {
        const source = viewSource()
        store.setDataSource(source)
        await store.loadPage()

        store.zoomTo({ from: 1700000200000, to: 1700000400000 })
        await vi.waitFor(() => expect(store.histogram?.firstTs).toBe(1700000200000))

        store.followRows({ from: 1700000250000, to: 1700000300000 })

        expect(store.viewRange).toEqual({ from: 1700000200000, to: 1700000400000 })
    })

    it("does not jump to rows that were already outside the view", async () => {
        const source = viewSource()
        store.setDataSource(source)
        await store.loadPage()

        store.zoomTo({ from: 1700000200000, to: 1700000400000 })
        await vi.waitFor(() => expect(store.histogram?.firstTs).toBe(1700000200000))

        // the view was zoomed elsewhere: these rows never crossed its edge
        store.followRows({ from: 1700000100000, to: 1700000150000 })

        expect(store.viewRange).toEqual({ from: 1700000200000, to: 1700000400000 })
    })

    it("bounds one slide to a few band-widths", async () => {
        const source = viewSource()
        store.setDataSource(source)
        await store.loadPage()

        store.zoomTo({ from: 1700000200000, to: 1700000400000 })
        await vi.waitFor(() => expect(store.histogram?.firstTs).toBe(1700000200000))

        // on the chart, then a reload of the rows puts them far behind it
        store.followRows({ from: 1700000390000, to: 1700000395000 })
        store.followRows({ from: 1700000010000, to: 1700000015000 })

        // the view slid three band-widths towards them, not the whole way
        expect(store.viewRange).toEqual({ from: 1700000185000, to: 1700000385000 })
    })

    it("does not follow while the chart has not caught up with the zoom", async () => {
        const source = viewSource()
        store.setDataSource(source)
        await store.loadPage()

        store.zoomTo({ from: 1700000200000, to: 1700000400000 })
        // the read has not landed: the drawn chart is still the whole buffer
        store.followRows({ from: 1700000100000, to: 1700000150000 })

        expect(store.viewRange).toEqual({ from: 1700000200000, to: 1700000400000 })
    })

    it("resets the zoom but keeps the timeframe filter", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.applyTimeframe({ from: 1700000000, to: 1700001000 })
        store.resetZoom()

        expect(store.viewRange).toBeNull()
        expect(store.datepicker).toEqual({ from: 1700000000, to: 1700001000 })
    })

    it("clearing the timeframe zooms all the way out", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.applyTimeframe({ from: 1700000000, to: 1700005000 })
        store.applyTimeframe({ from: 1700001000, to: 1700004000 })
        store.clearTimeframe()

        expect(store.viewRange).toBeNull()
        expect(store.datepicker).toEqual({ from: 0, to: 0 })
    })
})

describe("paging the window", () => {
    it("loads newer records and puts them on top", async () => {
        const older = { ...page(), items: [message(2), message(1)], hasMoreAfter: true }
        const newerPage = { ...page(), items: [message(5), message(4)], hasMoreBefore: true, hasMoreAfter: false }

        const { source } = fakeSource(async query => (query.afterSeq ? newerPage : older))
        store.setDataSource(source)
        await store.loadPage()

        expect(store.hasNewer).toBe(true)
        expect(store.hasOlder).toBe(true)

        await store.loadNewer()

        // the default display is oldest on top: the newer records land at the bottom
        expect(store.displayRows.map(row => row.msg.seq)).toEqual([1, 2, 4, 5])
        expect(store.hasNewer).toBe(false)
    })

    it("shows the newest page oldest-first by default", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        expect(store.displayRows.map(row => row.msg.seq)).toEqual([1, 2, 3])
    })

    it("does not load newer when the window already reaches the newest records", async () => {
        const { source, calls } = fakeSource(async () => page({ hasMoreAfter: false }))
        store.setDataSource(source)
        await store.loadPage()

        await store.loadNewer()

        // no request: there is nothing after the newest record on screen
        expect(calls.length).toBe(1)
    })

    it("reports what the read cost", async () => {
        const { source } = fakeSource(async () => page({ scanned: 103344, elapsedMs: 120 }))
        store.setDataSource(source)

        await store.loadPage()

        expect(store.scanLabel).toBe("read in 120 ms")
    })

    it("reports a read too fast to time", async () => {
        const { source } = fakeSource(async () => page({ scanned: 34, elapsedMs: 0 }))
        store.setDataSource(source)

        await store.loadPage()

        expect(store.scanLabel).toBe("read in 0 ms")
    })
})

describe("the visible window", () => {
    const queries = (source: DataSource) =>
        (source.fetchPage as ReturnType<typeof vi.fn>).mock.calls.map(call => call[0] as RecordsQuery)

    it("moves the page with a time cursor inside the timeframe", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.applyTimeframe({ from: 1700000000, to: 1700001000 })
        const before = queries(source).at(-1)!

        await store.loadWindow(1700000500000)
        const after = queries(source).at(-1)!

        expect(store.loadCursor).toBe(1700000500000)
        expect(after.timeTo).toBe(1700000500000)
        expect(before.timeTo).toBe(1700001000000)
    })

    it("forgets the cursor when the timeframe changes", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.applyTimeframe({ from: 1700000000, to: 1700001000 })
        await store.loadWindow(1700000500000)
        expect(store.loadCursor).toBe(1700000500000)

        store.applyTimeframe({ from: 1700002000, to: 1700003000 })
        expect(store.loadCursor).toBeNull()
    })

    it("treats a cursor at the end of the timeframe as the newest page", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.applyTimeframe({ from: 1700000000, to: 1700001000 })
        await store.loadWindow(1700001000000)

        expect(store.loadCursor).toBeNull()
    })

    it("reports the time span the rows cover", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        // message(n) is stamped 1700000000000 + n milliseconds
        expect(store.loadedWindow).toEqual({ from: 1700000000001, to: 1700000000003 })
    })

    it("pages with the configured size", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        expect(queries(source).at(-1)!.limit).toBe(500)

        store.setPageSize(2000)
        await vi.waitFor(() => expect(queries(source).at(-1)!.limit).toBe(2000))
    })
})

describe("facet counts", () => {
    const facetPage = (error: number, info: number): FacetsPage => ({
        facets: { Level: [{ value: "error", count: error }, { value: "info", count: info }] },
        facetRecords: error + info,
        scanned: error + info,
        elapsedMs: 1,
    })

    const countOf = (name: string, value: string) =>
        store.facets[name]?.items.find(item => item.label === value)?.count

    it("does not change when another page of records is loaded", async () => {
        const { source } = fakeSource(async () => page())
        source.fetchFacets = vi.fn(async () => facetPage(2, 1))

        store.setDataSource(source)
        await store.loadPage()
        await vi.waitFor(() => expect(countOf("Level", "error")).toBe(2))

        // the next page carries different counts of its own: the sidebar must not
        // take them
        ;(source.fetchPage as ReturnType<typeof vi.fn>).mockImplementation(async () =>
            page({
                facets: { Level: [{ value: "error", count: 99 }, { value: "info", count: 1 }] },
                hasMoreBefore: true,
            }),
        )

        await store.loadOlder()

        expect(countOf("Level", "error")).toBe(2)
        expect(store.facetRecords).toBe(3)
    })

    it("counts the whole buffer, query included", async () => {
        const { source } = fakeSource(async () => page())
        source.fetchFacets = vi.fn(async () => facetPage(3, 1))
        store.setDataSource(source)
        await store.loadPage()
        await store.loadFacets(true)

        const scanOf = () => ((source.fetchFacets as ReturnType<typeof vi.fn>).mock.calls.at(-1)![0] as RecordsQuery).scan

        // no query: the count describes the whole buffer (a scan cap hid the
        // older records behind a 200k cut)
        expect(scanOf()).toBe(0)

        // a facet selection reads the index — still no budget
        store.facets = {
            Level: { name: "Level", toggled: true, items: [{ label: "error", count: 3, selected: true }] },
        } as any
        await store.loadFacets(true)
        expect(scanOf()).toBe(0)

        // an expression query scans the whole buffer too: the server memoises
        // the verdicts, and a budget here made the count disagree with the
        // records read
        store.applySearchQuery('level == "error"')
        await store.loadFacets(true)
        expect(scanOf()).toBe(0)
    })

    it("is read from the facet source, over the whole buffer", async () => {
        const { source } = fakeSource(async () => page())
        source.fetchFacets = vi.fn(async () => facetPage(10, 40))

        store.setDataSource(source)
        await store.loadPage()
        await vi.waitFor(() => expect(countOf("Level", "error")).toBe(10))

        expect(source.fetchFacets).toHaveBeenCalled()
        expect(store.facetRecords).toBe(50)
    })
})

describe("scrolling away from a clicked bar", () => {
    const queries = (source: DataSource) =>
        (source.fetchPage as ReturnType<typeof vi.fn>).mock.calls.map(call => call[0] as RecordsQuery)

    it("lifts the cursor when the window grows forward", async () => {
        const { source } = fakeSource(async () => page({ hasMoreAfter: true }))
        store.setDataSource(source)
        await store.loadPage()

        store.applyTimeframe({ from: 1700000000, to: 1700001000 })
        await store.loadWindow(1700000500000)

        const placed = queries(source).at(-1)!
        expect(placed.timeTo).toBe(1700000500000)
        expect(store.loadCursor).toBe(1700000500000)

        await store.loadNewer()

        const forward = queries(source).at(-1)!

        // the cursor placed the first page; going forward is bounded by the
        // timeframe only, or nothing newer could ever load
        expect(store.loadCursor).toBeNull()
        expect(forward.timeTo).toBe(1700001000000)
        expect(forward.afterSeq).toBeGreaterThan(0)
    })

    it("keeps the cursor when the window grows backward", async () => {
        const { source } = fakeSource(async () => page({ hasMoreBefore: true }))
        store.setDataSource(source)
        await store.loadPage()

        store.applyTimeframe({ from: 1700000000, to: 1700001000 })
        await store.loadWindow(1700000500000)
        await store.loadOlder()

        expect(store.loadCursor).toBe(1700000500000)
        expect(queries(source).at(-1)!.beforeSeq).toBeGreaterThan(0)
    })
})

describe("evicting rows", () => {
    /** A page of `count` records ending at `endSeq`, newest first. */
    const seqPage = (endSeq: number, count: number, overrides: Partial<RecordsPage> = {}): RecordsPage => ({
        ...page(),
        items: Array.from({ length: count }, (_, index) => message(endSeq - index)),
        firstSeq: 1,
        lastSeq: 60_000,
        hasMoreBefore: true,
        hasMoreAfter: true,
        ...overrides,
    })

    const source = (): { source: DataSource, loads: () => number } => {
        let next = 10_000
        const fetchPage = vi.fn(async (query: RecordsQuery) => {
            if (query.beforeSeq === undefined) {
                return seqPage(next, 500)
            }

            next -= 500

            return seqPage(next, 500)
        })

        const fake = {
            fetchPage,
            fetchHistogram: vi.fn(async () => ({ firstTs: 0, lastTs: 1, bucketMs: 1, counts: [0], matched: 0, scanned: 0, truncated: false, group: "", groups: [] })),
            fetchFacets: vi.fn(async () => ({ facets: {}, facetRecords: 0, scanned: 0, elapsedMs: 0 })),
            latestSeq: vi.fn(async () => 60_000),
        } as unknown as DataSource

        return { source: fake, loads: () => fetchPage.mock.calls.length }
    }

    it("keeps the window bounded while scrolling back", async () => {
        const fake = source()
        store.setDataSource(fake.source)
        await store.loadPage()

        let dropped = 0

        for (let i = 0; i < 14; i++) {
            const shift = await store.loadOlder()
            dropped += shift?.dropped ?? 0
        }

        expect(store.displayRows.length).toBeLessThanOrEqual(5_000)
        expect(dropped).toBeGreaterThan(0)
        expect(fake.loads()).toBeGreaterThan(10)
    })

    it("drops the newest rows when walking back, not the ones on screen", async () => {
        const fake = source()
        store.setDataSource(fake.source)
        await store.loadPage()

        for (let i = 0; i < 14; i++) {
            await store.loadOlder()
        }

        const seqs = store.displayRows.map(row => row.msg.seq ?? 0)

        // the window is a contiguous run of sequence numbers ending at the oldest
        // page fetched
        expect(Math.max(...seqs) - Math.min(...seqs)).toBe(seqs.length - 1)
        expect(Math.min(...seqs)).toBeLessThan(4_000)
    })
})

describe("time-bounded reads", () => {
    it("sends the window bounds with the page and the facets", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        store.applyTimeframe({ from: 1700000000, to: 1700003600 })

        await store.loadPage()
        await store.loadFacets(true)

        const pageQuery = (source.fetchPage as ReturnType<typeof vi.fn>).mock.calls.at(-1)![0] as RecordsQuery
        const facetQuery = (source.fetchFacets as ReturnType<typeof vi.fn>).mock.calls.at(-1)![0] as RecordsQuery

        for (const query of [pageQuery, facetQuery]) {
            expect(query.timeFrom).toBe(1700000000000)
            expect(query.timeTo).toBe(1700003600000)
        }
    })

    it("names the window in 24-hour times, and 'beginning' when only the end is set", () => {
        const at = (hour: number, minute: number) =>
            Math.floor(new Date(2026, 11, 22, hour, minute, 0).getTime() / 1000)

        store.datepicker = { from: at(14, 19), to: at(16, 30) }
        expect(store.datepickerLabel).toBe("Dec 22, 14:19 – 16:30")

        store.datepicker = { from: 0, to: at(16, 30) }
        expect(store.datepickerLabel).toBe("beginning – Dec 22, 16:30")
    })

    it("tightens the upper bound to the cursor when a bar was clicked", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        store.applyTimeframe({ from: 1700000000, to: 1700003600 })
        await store.loadWindow(1700001800000)

        const query = (source.fetchPage as ReturnType<typeof vi.fn>).mock.calls.at(-1)![0] as RecordsQuery

        expect(query.timeTo).toBe(1700001800000)
        expect(query.timeFrom).toBe(1700000000000)
    })
})

describe("grouping the chart", () => {
    it("asks the histogram for the chosen facet", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.setGroupBy("Method")
        await vi.waitFor(() => expect((source.fetchHistogram as ReturnType<typeof vi.fn>).mock.calls.length).toBeGreaterThan(0))

        const query = (source.fetchHistogram as ReturnType<typeof vi.fn>).mock.calls.at(-1)![0] as RecordsQuery
        expect(query.group).toBe("Method")
        expect(store.groupBy).toBe("Method")
    })

    it("goes back to a single series when the facet disappears", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.setGroupBy("Method")
        await store.loadFacets(true)
        // the facet read for this buffer has no Method: the grouping cannot stand
        store.facets = { Level: { name: "Level", toggled: true, items: [] } }

        await vi.waitFor(() => expect(store.groupBy).toBeNull())
    })
})

describe("resetting the zoom", () => {
    it("forgets the zoom in one click and re-reads the newest window", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.applyTimeframe({ from: 1700000000, to: 1700001000 })
        await store.loadWindow(1700000500000)
        expect(store.zoomedIn).toBe(true)

        store.resetZoom()
        await vi.waitFor(() => expect(store.zoomedIn).toBe(false))

        // a second click is a no-op, not a page reload storm
        store.resetZoom()
        expect(store.zoomedIn).toBe(false)
    })
})

describe("row marks", () => {
    const markedPage = () => page({
        items: [
            message(3, { origin: { port: "", file: "", api_source: "", source: "pm2", service: "api" } }),
            message(2, { origin: { port: "", file: "", api_source: "", source: "mongodb", service: "listener" } }),
            message(1, { origin: { port: "8123", file: "", api_source: "" } }),
        ],
    })

    it("keeps starred marks across page rebuilds", async () => {
        const { source } = fakeSource(async () => markedPage())
        store.setDataSource(source)
        await store.loadPage()
        store.toggleRowMark(store.rows[1])

        await store.loadPage()

        expect(store.rows[1].starred).toBe(true)
    })

    it("searches the whole buffer and reports scan progress", async () => {
        const { source, calls } = fakeSource(async () => page())
        store.setDataSource(source)

        // a query read must see every record: scan=all, not the read budget
        store.applySearchQuery('raw == "needle"')
        await store.loadPage()
        expect(calls[calls.length - 1].fullScan).toBe(true)

        // an unqueryed window read keeps the budget
        store.applySearchQuery("")
        await store.loadPage()
        expect(calls[calls.length - 1].fullScan).toBeFalsy()

        // a facet selection reads the index: it scans the whole buffer too
        store.facets = {
            Level: { name: "Level", toggled: true, items: [{ label: "error", count: 1, selected: true }] },
        } as any
        await store.loadPage()
        expect(calls[calls.length - 1].fullScan).toBe(true)
        store.facets = {}

        // while a scan walks, the status endpoint feeds the progress
        store.applySearchQuery('raw == "needle"')
        ;(source as any).fetchScanStatus.mockResolvedValueOnce({
            records: { running: true, total: 100, scanned: 42, matched: 7, elapsed_ms: 5 },
        })
        await store.loadPage()
        await new Promise((resolve) => setTimeout(resolve, 400))
        expect(store.opProgress.records?.scanned).toBe(42)
        expect(store.opProgress.records?.matched).toBe(7)

        // and the poller stops itself once the scan reports done
        await new Promise((resolve) => setTimeout(resolve, 400))
    })

    it("asks the chart to split by origins and never drops that grouping", async () => {
        const { source } = fakeSource(async () => markedPage())
        store.setDataSource(source)
        await store.loadPage()

        store.setGroupBy("origins")
        await vi.waitFor(() => expect(
            (source.fetchHistogram as ReturnType<typeof vi.fn>).mock.calls.at(-1)![0].group,
        ).toBe("origins"))

        // the buffer's facets do not contain "origins" (it is not a facet):
        // the watcher must not reset the grouping away
        store.facets = { Level: { name: "Level", toggled: true, items: [] } }
        await nextTick()
        expect(store.groupBy).toBe("origins")
    })
})

describe("the context of one record (issue #88)", () => {
    it("reads around the seq with the query and the window lifted", async () => {
        const { source, calls } = fakeSource(async () => page())
        store.setDataSource(source)

        store.searchbar = 'level == "error"'
        await nextTick()
        store.datepicker = { from: 100, to: 200 }
        await store.loadPage()

        store.showContext(2)
        await nextTick()
        await new Promise(resolve => setTimeout(resolve, 0))

        const last = calls[calls.length - 1]
        expect(last.aroundSeq).toBe(2)
        expect(last.before).toBeGreaterThan(0)
        expect(last.after).toBeGreaterThan(0)
        expect(last.query).toBe("")
        expect(last.timeFrom).toBeUndefined()
        expect(last.fullScan).toBe(false)
        expect(store.contextSeq).toBe(2)

        // the user's own query and window are still there to go back to
        expect(store.searchbar).toBe('level == "error"')
        expect(store.datepicker.from).toBe(100)

        store.clearContext()
        await nextTick()
        await new Promise(resolve => setTimeout(resolve, 0))
        expect(store.contextSeq).toBeNull()
        const back = calls[calls.length - 1]
        expect(back.aroundSeq).toBeUndefined()
        expect(back.query).toBe('level == "error"')
    })

    it("does not page the context window", async () => {
        const { source, calls } = fakeSource(async () => page())
        store.setDataSource(source)
        store.showContext(2)
        await nextTick()
        await new Promise(resolve => setTimeout(resolve, 0))
        const before = calls.length
        expect(await store.loadOlder()).toBeNull()
        expect(calls.length).toBe(before)
    })
})

describe("jumping between marked lines (issue #88)", () => {
    it("walks the marked rows and wraps around", async () => {
        const { source } = fakeSource(async () => page({
            items: [message(3), message(2), message(1)],
        }))
        store.setDataSource(source)
        await store.loadPage()

        // mark the middle and the last row of the window
        store.displayRows[1].starred = true
        store.displayRows[2].starred = true

        // oldest on top: the marks sit on seq 2 and 3
        expect(store.jumpToMarked(1)?.msg.seq).toBe(2)
        expect(store.jumpToMarked(1)?.msg.seq).toBe(3)
        expect(store.jumpToMarked(1)?.msg.seq).toBe(2)
        expect(store.jumpToMarked(-1)?.msg.seq).toBe(3)
    })

    it("returns nothing when no row is marked", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()
        expect(store.jumpToMarked(1)).toBeNull()
    })
})
