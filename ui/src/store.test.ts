// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vitest"
import { createPinia, setActivePinia } from "pinia"
import { nextTick } from "vue"

// The wasm bridge is replaced here: these tests are about the filtering
// pipeline (payload shape, ordering, error handling), not about the engine.
const setQuery = vi.fn<(query: string) => string | undefined>()
const filterData = vi.fn<(payload: Record<string, unknown>[]) => unknown>()

vi.mock("./breser", async importOriginal => {
    const actual = await importOriginal<typeof import("./breser")>()

    return {
        ...actual,
        BreserInit: vi.fn(),
        BreserSetQuery: (query: string) => setQuery(query),
        BreserFilterData: (payload: Record<string, unknown>[]) => filterData(payload),
    }
})

import { useMainStore } from "./store"
import type { Message } from "./types"

const message = (n: number, level = "info"): Message => ({
    id: `m${n}`,
    log_type: 1,
    content: JSON.stringify({ level, n }),
    json_content: { level, n },
    is_json: true,
    ts: 1700000000000 + n,
})

const textMessage = (n: number, content: string): Message => ({
    id: `t${n}`,
    log_type: 1,
    content,
    is_json: false,
    ts: 1700000000000 + n,
})

const row = (msg: Message) => ({ id: msg.id, orderKey: 0, msg, cells: [], fields: [], facets: [] })

const rowsOf = (store: ReturnType<typeof useMainStore>) =>
    store.displayRows.map(r => Number((r.msg.json_content as any)?.n ?? r.msg.content))

let store: ReturnType<typeof useMainStore>

beforeEach(() => {
    setActivePinia(createPinia())
    store = useMainStore()

    setQuery.mockReset()
    setQuery.mockReturnValue(undefined)

    filterData.mockReset()
    // default engine behaviour: keep the rows whose bare `level` is "error"
    filterData.mockImplementation(payload => ({
        result: payload.map(row => row.level === "error"),
    }))
})

describe("breser filtering", () => {
    it("filters with a bare field path", async () => {
        store.rows.push(row(message(1, "error")), row(message(2, "info")), row(message(3, "error")))

        store.searchbar = 'level == "error"'
        await nextTick()

        expect(setQuery).toHaveBeenCalledWith('level == "error"')
        expect(rowsOf(store)).toEqual([3, 1]) // desc ordering applied after filtering
    })

    it("sends the documented root and the bare fields to the engine", async () => {
        store.rows.push(row(message(1, "error")))

        store.searchbar = 'data.level == "error"'
        await nextTick()

        // displayRows is a computed: reading it is what runs the filter
        expect(store.displayRows).toHaveLength(1)

        const payload = filterData.mock.calls[0][0]
        expect(payload[0].level).toBe("error")
        expect(payload[0].data).toEqual({ level: "error", n: 1 })
        expect(payload[0].raw).toBe('{"level":"error","n":1}')
        expect(payload[0].ts).toBe(1700000000001)
    })

    it("keeps rows and reports a query that cannot be evaluated", async () => {
        store.rows.push(row(message(1, "error")), row(message(2, "info")))

        filterData.mockReturnValue({ error: "length expects a string, array or object, got <nil>" })

        store.searchbar = '@length(missing) > 0'
        await nextTick()

        expect(store.displayRows).toHaveLength(2)
        expect(store.breserEvalError).toContain("length expects")
        expect(store.searchbarValid).toBe("")
    })

    it("empties the table and reports a syntax error", async () => {
        store.rows.push(row(message(1, "error")))

        setQuery.mockReturnValue("parsing errors: [unexpected token type: ILLEGAL]")

        store.searchbar = 'level = "error"'
        await nextTick()

        expect(store.displayRows).toHaveLength(0)
        expect(store.searchbarValid).toContain("parsing errors")
    })

    it("re-applies a query typed before the first row arrived", async () => {
        store.searchbar = 'level == "error"'
        await nextTick()

        // no rows yet, so nothing is filtered and nothing is sent to the engine
        expect(filterData).not.toHaveBeenCalled()

        store.rows.push(row(message(1, "error")), row(message(2, "info")))
        await nextTick()

        expect(rowsOf(store)).toEqual([1])
    })

    it("clears the query when the search bar is emptied", async () => {
        store.rows.push(row(message(1, "error")), row(message(2, "info")))

        store.searchbar = 'level == "error"'
        await nextTick()
        expect(store.displayRows).toHaveLength(1)

        store.searchClear()
        await nextTick()

        expect(store.displayRows).toHaveLength(2)
    })

    it("uses the regex search when the logs are not JSON", async () => {
        store.rows.push(row(textMessage(1, "database error here")), row(textMessage(2, "all good")))

        store.searchbar = "error"
        await nextTick()

        expect(setQuery).not.toHaveBeenCalled()
        expect(store.displayRows).toHaveLength(1)
        expect(store.displayRows[0].msg.content).toContain("error")
    })

    it("does not filter on regex search below three characters", async () => {
        store.rows.push(row(textMessage(1, "database error here")), row(textMessage(2, "all good")))

        store.searchbar = "er"
        await nextTick()

        expect(store.displayRows).toHaveLength(2)
    })
})

describe("demo mode detection", () => {
    const withUrl = (url: string, run: () => void) => {
        const previous = window.location.href
        window.history.pushState({}, "", url)
        try {
            run()
        } finally {
            window.history.pushState({}, "", previous)
        }
    }

    beforeEach(() => {
        setActivePinia(createPinia())
    })

    it("enables demo mode for ?demo", () => {
        withUrl("/?demo", () => {
            const local = useMainStore()
            expect(local.demoMode).toBe(true)
        })
    })

    it("keeps the older ?demo_mode spelling working", () => {
        withUrl("/?demo_mode", () => {
            const local = useMainStore()
            expect(local.demoMode).toBe(true)
        })
    })

    it("stays off without the parameter", () => {
        withUrl("/", () => {
            const local = useMainStore()
            expect(local.demoMode).toBe(false)
        })
    })
})
