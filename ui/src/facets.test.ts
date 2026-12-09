import { describe, expect, it } from "vitest"
import { uniqueFacets } from "./facets"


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
