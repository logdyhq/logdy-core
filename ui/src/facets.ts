import type { Facet } from "./types"


export const uniqueFacets = (facets: Facet[]): Facet[] => {
    const seen = new Set<string>()
    return facets.filter(f => {
        const key = JSON.stringify([f.name, f.value])
        if (seen.has(key)) {
            return false
        }
        seen.add(key)
        return true
    })
}
