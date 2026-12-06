import { describe, expect, it } from "vitest"
import { rowMatchesSelectedFacets, uniqueFacets } from "./facets"

describe("rowMatchesSelectedFacets", () => {
    it("matches a single selected facet", () => {
        const facets = [{ name: "kind", value: "info" }]
        expect(rowMatchesSelectedFacets(facets, { kind: ["info"] })).toBe(true)
        expect(rowMatchesSelectedFacets(facets, { kind: ["error"] })).toBe(false)
    })

    it("matches duplicate facets on a row (logdy-core#122)", () => {
        const facets = [{ name: "kind", value: "info" }, { name: "kind", value: "info" }]
        expect(rowMatchesSelectedFacets(facets, { kind: ["info"] })).toBe(true)
    })

    it("requires a match for each selected name", () => {
        const facets = [{ name: "kind", value: "info" }, { name: "host", value: "a" }]
        expect(rowMatchesSelectedFacets(facets, { kind: ["info"], host: ["a"] })).toBe(true)
        expect(rowMatchesSelectedFacets(facets, { kind: ["info"], host: ["b"] })).toBe(false)
        expect(rowMatchesSelectedFacets([facets[0], facets[0]], { kind: ["info"], host: ["a"] })).toBe(false)
    })

    it("accepts any selected value within a name", () => {
        const facets = [{ name: "kind", value: "info" }, { name: "kind", value: "error" }]
        expect(rowMatchesSelectedFacets(facets, { kind: ["info", "error"] })).toBe(true)
    })

    it("matches all rows when nothing is selected", () => {
        expect(rowMatchesSelectedFacets([{ name: "kind", value: "info" }], {})).toBe(true)
        expect(rowMatchesSelectedFacets([], {})).toBe(true)
    })

    it("rejects a row without the selected facet", () => {
        expect(rowMatchesSelectedFacets([], { kind: ["info"] })).toBe(false)
    })
})

describe("uniqueFacets", () => {
    it("counts identical facets from different cells only once per row", () => {
        const facet = { name: "kind", value: "info" }
        expect(uniqueFacets([facet, { ...facet }])).toEqual([facet])
    })

    it("preserves distinct names and values without delimiter collisions", () => {
        const facets = [
            { name: "kind", value: "info" },
            { name: "kind", value: "error" },
            { name: "host", value: "info" },
            { name: "a|b", value: "c" },
            { name: "a", value: "b|c" }
        ]
        expect(uniqueFacets(facets)).toEqual(facets)
        expect(uniqueFacets([])).toEqual([])
    })
})
