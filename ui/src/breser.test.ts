// @vitest-environment jsdom
import { describe, it, expect } from "vitest"
import { buildFilterObject, buildFilterPayload, interpretFilterResult } from "./breser"

describe("interpretFilterResult", () => {
    it("returns the indices of the matching records", () => {
        const out = interpretFilterResult({ result: [true, false, true] }, 3)

        expect(out.error).toBeUndefined()
        expect(out.indices).toEqual([0, 2])
    })

    it("returns an empty index list when nothing matches", () => {
        const out = interpretFilterResult({ result: [false, false] }, 2)

        expect(out.indices).toEqual([])
    })

    it("surfaces runtime errors instead of ignoring them", () => {
        const out = interpretFilterResult({ error: "length expects a string, array or object, got <nil>", index: 0 }, 10)

        expect(out.error).toContain("length expects")
        expect(out.indices).toBeUndefined()
    })

    it("ignores results whose length does not match the data set", () => {
        expect(interpretFilterResult({ result: [true] }, 5)).toEqual({})
        expect(interpretFilterResult({}, 5)).toEqual({})
        expect(interpretFilterResult(undefined, 5)).toEqual({})
    })

    it("handles an empty data set", () => {
        expect(interpretFilterResult({ result: [] }, 0)).toEqual({ indices: [] })
    })
})

describe("buildFilterObject", () => {
    it("exposes the document under data and at the top level", () => {
        const object = buildFilterObject({
            content: '{"level":"error"}',
            json_content: { level: "error", duration: 12 },
            ts: 1700000000000,
            origin: { file: "app.log" },
        })

        expect(object.level).toBe("error")
        expect(object.duration).toBe(12)
        expect(object.data).toEqual({ level: "error", duration: 12 })
        expect(object.raw).toBe('{"level":"error"}')
        expect(object.ts).toBe(1700000000000)
        expect(object.origin).toEqual({ file: "app.log" })
    })

    it("does not spread arrays onto the object", () => {
        const object = buildFilterObject({ content: "[1,2]", json_content: [1, 2], ts: 1 })

        expect(object["0"]).toBeUndefined()
        expect(object.data).toEqual([1, 2])
    })

    it("lets the envelope win over same-named log fields", () => {
        const object = buildFilterObject({
            content: "line",
            json_content: { raw: "log raw", ts: 1, data: "nested" },
            ts: 99,
        })

        expect(object.raw).toBe("line")
        expect(object.ts).toBe(99)
        expect(object.data).toEqual({ raw: "log raw", ts: 1, data: "nested" })
    })

    it("builds one object per message", () => {
        const payload = buildFilterPayload([
            { content: "a", json_content: { n: 1 }, ts: 1 },
            { content: "b", json_content: { n: 2 }, ts: 2 },
        ])

        expect(payload.map(o => o.n)).toEqual([1, 2])
    })
})
