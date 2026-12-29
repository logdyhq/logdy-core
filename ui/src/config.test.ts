import { describe, it, expect, vi, afterEach } from "vitest"
import { Layout } from "./config"
import type { Column, Message, Settings } from "./types"

const settings = (): Settings => ({
    maxMessages: 1000,
    entriesOrder: "asc",
    leftColWidth: 200,
    drawerColWidth: 900,
    middlewares: [],
})

const message = (overrides: Partial<Message> = {}): Message => ({
    id: "m1",
    log_type: 1,
    content: "hello world",
    is_json: false,
    ts: 1700000000000,
    ...overrides,
})

const column = (name: string, code: string, extra: Partial<Column> = {}): Column => ({
    id: `col-${name}`,
    name,
    handlerTsCode: code,
    ...extra,
})

const layoutWith = (columns: Column[], overrides: Partial<Settings> = {}): Layout => {
    const layout = new Layout("main", { ...settings(), ...overrides })
    layout.loadFromObj({ name: "main", settings: { ...settings(), ...overrides }, columns })
    return layout
}

describe("Layout: construction", () => {
    it("starts empty", () => {
        const layout = new Layout("main", settings())

        expect(layout.name).toBe("main")
        expect(layout.columns).toEqual([])
        expect(layout.settings.maxMessages).toBe(1000)
    })
})

describe("Layout: loadFromObj", () => {
    it("restores name, settings and columns", () => {
        const layout = layoutWith([
            column("level", `(line: Message): CellHandler => ({ text: line.content })`),
        ], { maxMessages: 42 })

        expect(layout.settings.maxMessages).toBe(42)
        expect(layout.columns).toHaveLength(1)
        expect(layout.columns[0].name).toBe("level")
    })

    it("compiles a handler that can be called right away", () => {
        const layout = layoutWith([
            column("upper", `(line: Message): CellHandler => ({ text: line.content.toUpperCase() })`),
        ])

        expect(layout.columns[0].handler!(message({ content: "abc" }))).toEqual({ text: "ABC" })
    })

    it("stringifies non string handler output", () => {
        const layout = layoutWith([
            column("obj", `(line: Message): CellHandler => ({ text: { a: 1 } })`),
        ])

        expect(layout.columns[0].handler!(message())).toEqual({ text: '{"a":1}' })
    })

    it("turns a throwing handler into an error cell", () => {
        const layout = layoutWith([
            column("boom", `(line: Message): CellHandler => { throw new Error("nope") }`),
        ])

        const out = layout.columns[0].handler!(message())
        expect(out.error).toContain("nope")
        expect(out.text).toBeUndefined()
    })

    it("loads a declarative column (from/type, no JavaScript) without compiling a handler", () => {
        const layout = new Layout("main", settings())
        layout.loadFromObj({
            name: "main",
            settings: settings(),
            columns: [
                { id: "when", name: "When", from: "ts", type: "timestamp", dateFormat: "2006-01-02T15:04:05.999Z", faceted: true },
                { id: "level", name: "Level", from: "level", type: "string" },
            ],
        })

        expect(layout.columns.map(c => c.name)).toEqual(["When", "Level"])
        expect(layout.columns[0]).toMatchObject({ from: "ts", type: "timestamp", faceted: true })
        expect(layout.columns[0].handler).toBeUndefined()
    })

    it("still compiles the columns that do have a handler next to declarative ones", () => {
        const layout = new Layout("main", settings())
        layout.loadFromObj({
            name: "main",
            settings: settings(),
            columns: [
                { id: "n", name: "N", from: "n", type: "number" },
                { id: "up", name: "Up", handlerTsCode: `(line: Message): CellHandler => ({ text: line.content.toUpperCase() })` },
            ],
        })

        expect(layout.columns[0].handler).toBeUndefined()
        expect(layout.columns[1].handler!(message({ content: "abc" }))).toEqual({ text: "ABC" })
    })

    it("replaces previous columns when loading twice", () => {
        const layout = layoutWith([column("a", `() => ({ text: "a" })`)])
        layout.loadFromObj({ name: "other", settings: settings(), columns: [column("b", `() => ({ text: "b" })`)] })

        expect(layout.name).toBe("other")
        expect(layout.columns.map(c => c.name)).toEqual(["b"])
    })
})

describe("Layout: toObj", () => {
    it("serialises the layout and round trips", () => {
        const original = layoutWith([
            column("level", `(line: Message): CellHandler => ({ text: line.content })`, { hidden: true, faceted: true }),
        ])

        const obj = original.toObj() as { name: string, settings: Settings, columns: Column[] }
        expect(obj.name).toBe("main")
        expect(obj.columns[0].hidden).toBe(true)

        const restored = new Layout("x", settings())
        restored.loadFromObj(JSON.parse(JSON.stringify(obj)))

        expect(restored.columns[0].handler!(message())).toEqual({ text: "hello world" })
    })
})

describe("Layout: add", () => {
    it("assigns an id, index and default width and appends the column", () => {
        const layout = new Layout("main", settings())
        layout.add(column("level", `() => ({ text: "x" })`))

        expect(layout.columns).toHaveLength(1)
        expect(layout.columns[0].id).toMatch(/^\d+$/)
        expect(layout.columns[0].idx).toBe(0)
        expect(layout.columns[0].width).toBe(150)
    })

    it("keeps an explicitly provided width", () => {
        const layout = new Layout("main", settings())
        layout.add(column("level", `() => ({ text: "x" })`, { width: 320 }))

        expect(layout.columns[0].width).toBe(320)
    })

    it("keeps the column order", () => {
        const layout = new Layout("main", settings())
        layout.add(column("a", `() => ({ text: "a" })`))
        layout.add(column("b", `() => ({ text: "b" })`))

        expect(layout.columns.map(c => c.name)).toEqual(["a", "b"])
        expect(layout.columns[1].idx).toBe(1)
    })

    it("does not compile a handler when there is no code", () => {
        const layout = new Layout("main", settings())
        layout.add({ id: "x", name: "plain" })

        expect(layout.columns[0].handler).toBeUndefined()
    })
})

describe("Layout: update", () => {
    it("replaces the column and recompiles its handler", () => {
        const layout = layoutWith([column("a", `() => ({ text: "before" })`)])
        const updated = { ...layout.columns[0], handlerTsCode: `() => ({ text: "after" })` }

        layout.update(updated)

        expect(layout.columns).toHaveLength(1)
        expect(layout.columns[0].handler!(message())).toEqual({ text: "after" })
    })

    it("persists visibility changes", () => {
        const layout = layoutWith([column("a", `() => ({ text: "a" })`)])

        layout.update({ ...layout.columns[0], hidden: true })

        expect(layout.columns[0].hidden).toBe(true)
    })
})

describe("Layout: move", () => {
    it("swaps a column with its right neighbour", () => {
        const layout = layoutWith([
            column("a", `() => ({ text: "a" })`),
            column("b", `() => ({ text: "b" })`),
        ])

        layout.move("col-a", 1)

        expect(layout.columns.map(c => c.name)).toEqual(["b", "a"])
    })

    it("swaps a column with its left neighbour", () => {
        const layout = layoutWith([
            column("a", `() => ({ text: "a" })`),
            column("b", `() => ({ text: "b" })`),
        ])

        layout.move("col-b", -1)

        expect(layout.columns.map(c => c.name)).toEqual(["b", "a"])
    })
})

describe("Layout: removeColumn and getColumn", () => {
    it("removes the column by id", () => {
        const layout = layoutWith([
            column("a", `() => ({ text: "a" })`),
            column("b", `() => ({ text: "b" })`),
        ])

        layout.removeColumn("col-a")

        expect(layout.columns.map(c => c.name)).toEqual(["b"])
    })

    it("finds a column by id", () => {
        const layout = layoutWith([column("a", `() => ({ text: "a" })`)])

        expect(layout.getColumn("col-a").name).toBe("a")
    })
})

describe("Layout: processMiddlewareHandlers", () => {
    afterEach(() => {
        vi.restoreAllMocks()
    })

    it("compiles middleware and applies it to messages", () => {
        const layout = new Layout("main", settings())
        layout.settings.middlewares = [{
            id: "m",
            name: "uppercase",
            handlerTsCode: `(line: Message): Message => { line.content = line.content.toUpperCase(); return line }`,
        }]

        layout.processMiddlewareHandlers()

        const out = layout.settings.middlewares[0].handler!(message({ content: "abc" })) as Message
        expect(out.content).toBe("ABC")
    })

    it("returns the message unchanged when a middleware throws", () => {
        vi.spyOn(console, "error").mockImplementation(() => {})

        const layout = new Layout("main", settings())
        layout.settings.middlewares = [{
            id: "m",
            name: "broken",
            handlerTsCode: `(line: Message): Message => { throw new Error("boom") }`,
        }]

        layout.processMiddlewareHandlers()

        const msg = message({ content: "untouched" })
        expect(layout.settings.middlewares[0].handler!(msg)).toEqual(msg)
        expect(console.error).toHaveBeenCalled()
    })
})
