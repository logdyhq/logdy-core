// @vitest-environment jsdom
import { describe, expect, it, vi } from "vitest"

import { HttpDataSource, DEFAULT_LIMIT, DEFAULT_SCAN, toPage } from "./data"

const jsonResponse = (body: unknown, ok = true) => ({
    ok,
    status: ok ? 200 : 400,
    json: async () => body,
    text: async () => JSON.stringify(body),
})

const makeSource = (responder: (url: string) => unknown) => {
    const calls: string[] = []
    const fetchMock = vi.fn(async (url: string) => {
        calls.push(String(url))
        return jsonResponse(responder(String(url)))
    })

    return { source: new HttpDataSource(fetchMock as unknown as typeof fetch), calls }
}

describe("HttpDataSource", () => {
    it("asks for a window with the scan budget, and no facets", async () => {
        const { source, calls } = makeSource(() => ({ items: [] }))

        await source.fetchPage({})

        const url = calls[0]
        expect(url).toContain("limit=" + DEFAULT_LIMIT)
        expect(url).toContain("scan=" + DEFAULT_SCAN)
        // facets describe the buffer; a page that carried them used to drag the
        // sidebar with it
        expect(url).not.toContain("facets=")
        expect(url).toContain("order=desc")
    })

    it("sends the time window that bounds the scan", async () => {
        const { source, calls } = makeSource(() => ({ items: [] }))

        await source.fetchPage({ timeFrom: 1000, timeTo: 2000 })

        const params = new URLSearchParams(calls[0].split("?")[1])
        expect(params.get("from")).toBe("1000")
        expect(params.get("to")).toBe("2000")
    })

    it("sends the query, the page anchor and the order", async () => {
        const { source, calls } = makeSource(() => ({ items: [] }))

        await source.fetchPage({ query: 'level == "error"', beforeSeq: 42, descending: true })

        const params = new URLSearchParams(calls[0].split("?")[1])
        expect(params.get("q")).toBe('level == "error"')
        expect(params.get("before_seq")).toBe("42")
        expect(params.get("after_seq")).toBeNull()
        expect(params.get("order")).toBe("desc")
    })

    it("pages forwards when an after cursor is given", async () => {
        const { source, calls } = makeSource(() => ({ items: [] }))

        await source.fetchPage({ afterSeq: 7 })

        expect(calls[0]).toContain("after_seq=7")
    })

    it("turns the response into a page", async () => {
        const { source } = makeSource(() => ({
            items: [{ seq: 3, content: "a" }, { seq: 2, content: "b" }],
            facets: { Level: [{ value: "error", count: 2 }] },
            facet_records: 9,
            first_seq: 1,
            last_seq: 3,
            has_more_before: true,
            scanned: 9,
            truncated: false,
        }))

        const page = await source.fetchPage({})

        expect(page.items.map(item => item.seq)).toEqual([3, 2])
        expect(page.facets.Level).toEqual([{ value: "error", count: 2 }])
        expect(page.facetRecords).toBe(9)
        expect(page.firstSeq).toBe(1)
        expect(page.lastSeq).toBe(3)
        expect(page.hasMoreBefore).toBe(true)
    })

    it("surfaces a backend error instead of an empty table", async () => {
        const source = new HttpDataSource(
            (async () => ({
                ok: false,
                status: 400,
                text: async () => "invalid query",
                json: async () => ({}),
            })) as unknown as typeof fetch,
        )

        await expect(source.fetchPage({ query: "(" })).rejects.toThrow("invalid query")
    })

    it("reads the latest sequence for following", async () => {
        const { source } = makeSource(() => ({ last_seq: 1234 }))

        expect(await source.latestSeq()).toBe(1234)
    })
})

describe("toPage", () => {
    it("tolerates an older backend without facets", () => {
        const page = toPage({ items: [{ seq: 1 }] })

        expect(page.items).toHaveLength(1)
        expect(page.facets).toEqual({})
        expect(page.hasMoreBefore).toBe(false)
    })

    it("handles a response with no items at all", () => {
        const page = toPage({})

        expect(page.items).toEqual([])
        expect(page.firstSeq).toBe(0)
    })

    it("carries the buffer's dropped count", () => {
        const page = toPage({ items: [], dropped: 1234 })
        expect(page.dropped).toBe(1234)
    })

    it("normalises the wire's json payload to json_content", () => {
        const page = toPage({ items: [{ seq: 1, json: { message: "hi", nested: { a: 1 } } }] })

        expect((page.items[0] as any).json_content).toEqual({ message: "hi", nested: { a: 1 } })
    })
})

describe("facet selections", () => {
    it("sends one facet parameter per selected value", async () => {
        const { source, calls } = makeSource(() => ({ items: [] }))

        await source.fetchPage({ facets: { Level: ["error", "warn"], Service: ["api"] } })

        const facetParams = new URLSearchParams(calls[0].split("?")[1]).getAll("facet")
        expect(facetParams.sort()).toEqual(["Level:error", "Level:warn", "Service:api"])
    })

    it("sends the readable error message from the API", async () => {
        const source = new HttpDataSource(
            (async () => ({
                ok: false,
                status: 400,
                text: async () => JSON.stringify({ error: "query error: parsing errors: [unexpected token]" }),
                json: async () => ({}),
            })) as unknown as typeof fetch,
        )

        await expect(source.fetchPage({})).rejects.toThrow("query error: parsing errors: [unexpected token]")
    })
})
