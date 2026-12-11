import { describe, it, expect, vi } from "vitest"
import { applyMiddlewares, buildRowContent, columnFromField, runColumnHandler } from "./rows"
import { parseJsonSafe } from "./utils"
import { Layout } from "./config"
import type { CellHandler, CellHandlerWithError, Column, Message, Middleware } from "./types"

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

describe("rendered cells from the process", () => {
    it("uses the cell the Logdy process rendered", () => {
        const columns = columnsOf({ level: 1 })
        const handler = vi.fn(() => ({ text: "FROM_BROWSER" }))
        columns[0].handler = handler

        // the process keys its rendered cells by column id
        const message = { ...msg(), columns: { [columns[0].id]: { text: "FROM_SERVER" } } }
        const row = buildRowContent(columns, message)

        expect(row.cells[0].text).toBe("FROM_SERVER")
        expect(handler).not.toHaveBeenCalled()
    })

    it("runs the handler in the browser when there is no rendered cell", () => {
        const columns = columnsOf({ level: 1 })
        const handler = vi.fn(() => ({ text: "FROM_BROWSER" }))
        columns[0].handler = handler

        const row = buildRowContent(columns, msg())

        expect(row.cells[0].text).toBe("FROM_BROWSER")
        expect(handler).toHaveBeenCalledTimes(1)
    })
})

describe("applyMiddlewares", () => {
    const middleware = (handler: (line: Message) => Message | void) => ({ id: "m", name: "M", handler } as Middleware)

    it("does nothing when the process already applied them", () => {
        const handler = vi.fn((line: Message) => line)

        const result = applyMiddlewares([msg()], [middleware(handler)], true)

        expect(result).toHaveLength(1)
        expect(handler).not.toHaveBeenCalled()
    })

    it("applies them in the browser without a backend", () => {
        const result = applyMiddlewares(
            [msg()],
            [middleware(line => ({ ...line, content: "MW:" + line.content }))],
            undefined,
        )

        expect(result[0].content).toMatch(/^MW:\{/)
        expect(result).toHaveLength(1)
    })

    it("drops a message when a middleware returns nothing", () => {
        const result = applyMiddlewares([msg(), msg()], [middleware(() => undefined)], false)

        expect(result).toHaveLength(0)
    })
})

describe("columnFromField", () => {
    // the real path: layout.add compiles the generated code, runColumnHandler
    // executes it — the same two mechanisms the drawer's "add as column" uses
    const render = (path: string, m: Message): string | undefined => {
        const layout = new Layout("test", {} as any)
        layout.add(columnFromField(path))

        return runColumnHandler(layout.columns[0], m).text
    }

    const jsonRow = (json: unknown): Message => ({
        id: "m1",
        log_type: 1,
        content: JSON.stringify(json),
        is_json: true,
        json_content: json,
        ts: 1700000000000,
    })

    it("reads a simple key", () => {
        expect(render("level", jsonRow({ level: "debug" }))).toBe("debug")
    })

    it("reads a nested dotted path", () => {
        const row = jsonRow({ context: { operationName: "updateOne", duration: 2 } })
        expect(render("context.operationName", row)).toBe("updateOne")
        expect(render("context.duration", row)).toBe("2")
    })

    it("is safe for keys with quotes and odd characters", () => {
        const row = jsonRow({ 'we"ird key': 42, "a key": true })
        expect(render("we\"ird key", row)).toBe("42")
        expect(render("a key", row)).toBe("true")
    })

    it("renders objects and arrays as JSON", () => {
        const row = jsonRow({ payload: { a: 1 }, tags: ["x", "y"] })
        expect(render("payload", row)).toBe('{"a":1}')
        expect(render("tags", row)).toBe('["x","y"]')
    })

    it("renders empty text for missing paths, null and non-JSON rows", () => {
        expect(render("context.duration", jsonRow({ context: {} }))).toBe("")
        expect(render("a.b", jsonRow({ a: null }))).toBe("")
        expect(render("level", { id: "m1", log_type: 1, content: "plain", is_json: false, ts: 1 })).toBe("")
    })
})
