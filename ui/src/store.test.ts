// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vitest"
import { createPinia, setActivePinia } from "pinia"
import { nextTick } from "vue"

import { useMainStore } from "./store"
import { QueryError, type DataSource, type RecordsPage, type RecordsQuery } from "./data"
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

const fakeSource = (fetcher: (query: RecordsQuery) => Promise<RecordsPage>) => {
    const calls: RecordsQuery[] = []
    const source: DataSource = {
        fetchPage: vi.fn(async (query: RecordsQuery) => {
            calls.push(query)
            return fetcher(query)
        }),
        fetchHistogram: vi.fn(async () => ({
            firstTs: 1700000000000,
            lastTs: 1700000003000,
            bucketMs: 1000,
            counts: [1, 1, 1],
            matched: 3,
            scanned: 3,
            truncated: false,
        })),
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

    it("turns the timeframe into part of the query", async () => {
        const { source, calls } = fakeSource(async () => page())
        store.setDataSource(source)

        store.datepicker = { from: 1700000000, to: 1700000100 }
        await store.loadPage()

        expect(calls[0].query).toBe("ts >= 1700000000000 and ts <= 1700000100000")
    })

    it("combines the user query with the timeframe", async () => {
        const { source, calls } = fakeSource(async () => page())
        store.setDataSource(source)

        store.searchbar = 'level == "error"'
        await nextTick()
        store.datepicker = { from: 1700000000, to: 0 }
        await store.loadPage()

        expect(calls[0].query).toBe('(level == "error") and ts >= 1700000000000')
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

    it("zooms the chart into a fresh selection", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.applyTimeframe({ from: 1700000000, to: 1700001000 })

        expect(store.zoomedIn).toBe(true)
        expect(store.viewRange).toEqual({ from: 1700000000000, to: 1700001000000 })

        // the read is asynchronous: the histogram follows it
        await vi.waitFor(() => {
            const queries = histogramQueries(source)
            const last = queries[queries.length - 1]

            expect(last.fromTs).toBe(1700000000000)
            expect(last.toTs).toBe(1700001000000)
        })
    })

    it("does not zoom when the window is only moved", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.applyTimeframe({ from: 1700000000, to: 1700001000 })
        store.applyTimeframe({ from: 1700002000, to: 1700003000, zoom: false })

        expect(store.viewRange).toEqual({ from: 1700000000000, to: 1700001000000 })
        expect(store.datepicker).toEqual({ from: 1700002000, to: 1700003000 })
    })

    it("steps back one zoom level at a time", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.applyTimeframe({ from: 1700000000, to: 1700005000 })
        store.applyTimeframe({ from: 1700001000, to: 1700004000 })

        expect(store.viewRange).toEqual({ from: 1700001000000, to: 1700004000000 })

        store.zoomOut()
        expect(store.viewRange).toEqual({ from: 1700000000000, to: 1700005000000 })

        store.zoomOut()
        expect(store.viewRange).toBeNull()
        expect(store.zoomedIn).toBe(false)
    })

    it("clearing the timeframe zooms all the way out and forgets the history", async () => {
        const { source } = fakeSource(async () => page())
        store.setDataSource(source)
        await store.loadPage()

        store.applyTimeframe({ from: 1700000000, to: 1700005000 })
        store.applyTimeframe({ from: 1700001000, to: 1700004000 })
        store.clearTimeframe()

        expect(store.viewRange).toBeNull()
        expect(store.datepicker).toEqual({ from: 0, to: 0 })

        store.zoomOut()
        expect(store.viewRange).toBeNull()
    })
})
