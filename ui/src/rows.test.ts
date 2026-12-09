import { describe, it, expect } from "vitest"
import { buildRowContent, runColumnHandler } from "./rows"
import { parseJsonSafe } from "./utils"
import type { CellHandler, CellHandlerWithError, Column, Message } from "./types"

const msg = (overrides: Partial<Message> = {}): Message => ({
    id: "m1",
    log_type: 1,
    content: `{"requestId":"req-1","level":"info","user":"piotr"}`,
    is_json: true,
    json_content: { requestId: "req-1", level: "info", user: "piotr" },
    ts: 1700000000000,
    ...overrides,
})

const column = (
    name: string,
    handler: (m: Message) => CellHandlerWithError,
    extra: Partial<Column> = {},
): Column => ({
    id: `col-${name}`,
    name,
    handler,
    ...extra,
})

const columnsOf = (obj: Record<string, unknown>, hidden: string[] = []): Column[] =>
    Object.keys(obj).map(key =>
        column(key, (m: Message) => ({ text: String((m.json_content as Record<string, unknown>)[key]) }), {
            hidden: hidden.includes(key),
        })
    )

describe("buildRowContent", () => {
    it("splits visible columns into cells and hidden ones into fields", () => {
        const columns = columnsOf({ level: 1, requestId: 1, user: 1 }, ["user"])

        const row = buildRowContent(columns, msg())

        expect(row.cells.map(c => c.text)).toEqual(["info", "req-1"])
        expect(row.fields.map(c => c.text)).toEqual(["piotr"])
    })

    it("resolves the correlation id by column name when an earlier column is hidden (#113)", () => {
        // `level` sits before `requestId` and is hidden - the old code used the
        // index of `requestId` in the full column list against the *visible*
        // cells array, so it correlated by the wrong column
        const columns = columnsOf({ level: 1, requestId: 1, user: 1 }, ["level"])

        const row = buildRowContent(columns, msg(), "requestId")

        expect(row.correlationId).toBe("req-1")
    })

    it("resolves the correlation id even when the correlation column itself is hidden", () => {
        const columns = columnsOf({ level: 1, requestId: 1 }, ["requestId"])

        const row = buildRowContent(columns, msg(), "requestId")

        expect(row.correlationId).toBe("req-1")
        expect(row.fields.map(c => c.text)).toEqual(["req-1"])
    })

    it("returns no correlation id when the configured column does not exist", () => {
        const columns = columnsOf({ level: 1 })

        expect(buildRowContent(columns, msg(), "missingColumn").correlationId).toBeUndefined()
    })

    it("returns no correlation id when no correlation field is configured", () => {
        const columns = columnsOf({ level: 1, requestId: 1 })

        expect(buildRowContent(columns, msg()).correlationId).toBeUndefined()
    })

    it("keeps the isJson metadata of hidden columns (#94)", () => {
        const columns = [
            column("data", (m: Message) => ({ text: JSON.stringify(m.json_content), isJson: true }), { hidden: true }),
        ]

        const row = buildRowContent(columns, msg())

        expect(row.fields).toHaveLength(1)
        expect(row.fields[0].isJson).toBe(true)
        expect(parseJsonSafe(row.fields[0].text)).toEqual(msg().json_content)
    })

    it("runs each handler exactly once", () => {
        let calls = 0
        const columns = [
            column("a", () => { calls++; return { text: "a" } }),
            column("b", () => { calls++; return { text: "b" } }, { hidden: true }),
        ]

        buildRowContent(columns, msg())

        expect(calls).toBe(2)
    })

    it("collects facets from visible and hidden faceted columns without duplicates", () => {
        // two columns may share a facet name (e.g. derived from the same source);
        // the row must expose that facet only once
        const columns = [
            column("level", () => ({ text: "info" }), { faceted: true }),
            column("user", () => ({ text: "piotr" }), { faceted: true, hidden: true }),
            column("level", () => ({ text: "info" }), { faceted: true }),
        ]

        const row = buildRowContent(columns, msg())

        expect(row.facets).toEqual([
            { name: "level", value: "info" },
            { name: "user", value: "piotr" },
        ])
    })

    it("keeps handler errors contained to the failing cell", () => {
        const columns = [
            column("bad", () => { throw new Error("boom") }),
            column("good", () => ({ text: "ok" })),
        ]

        const row = buildRowContent(columns, msg())

        expect(row.cells.map(c => c.text)).toEqual(["error", "ok"])
    })
})

describe("runColumnHandler", () => {
    it("appends a facet for faceted columns with text", () => {
        const handler = runColumnHandler(column("lvl", () => ({ text: "info" }), { faceted: true }), msg())

        expect(handler.facets).toEqual([{ name: "lvl", value: "info" }])
    })

    it("does not append facets when the handler produced no text", () => {
        const handler = runColumnHandler(column("lvl", () => ({ error: "nope" }), { faceted: true }), msg())

        expect(handler.facets).toBeUndefined()
    })

    it("does not mutate a facets array produced by a reusable handler", () => {
        const shared: CellHandler = { text: "info", facets: [] }
        const col = column("lvl", () => shared, { faceted: true })

        runColumnHandler(col, msg())
        runColumnHandler(col, msg())

        expect(shared.facets).toHaveLength(2)
    })
})

describe("parseJsonSafe", () => {
    it("parses valid json", () => {
        expect(parseJsonSafe('{"a":1}')).toEqual({ a: 1 })
        expect(parseJsonSafe("[1,2]")).toEqual([1, 2])
    })

    it("returns undefined for plain text and missing values", () => {
        expect(parseJsonSafe("not json")).toBeUndefined()
        expect(parseJsonSafe("")).toBeUndefined()
        expect(parseJsonSafe(undefined)).toBeUndefined()
        expect(parseJsonSafe(null)).toBeUndefined()
    })
})

describe("runColumnHandler", () => {
    it("renders the cell the Logdy process sent", () => {
        const col = column("Level", () => {
            throw new Error("the handler must not run when the server rendered the cell")
        })

        const messageWithCells = msg({ columns: { [col.id]: { text: "SERVER", isJson: false } } })

        expect(runColumnHandler(col, messageWithCells)).toEqual({ text: "SERVER", isJson: false })
    })

    it("falls back to the handler when the message has no rendered cells", () => {
        const col = column("Level", (m: Message) => ({ text: String((m.json_content as Record<string, unknown>).level) }))

        expect(runColumnHandler(col, msg())).toEqual({ text: "info" })
    })
})
