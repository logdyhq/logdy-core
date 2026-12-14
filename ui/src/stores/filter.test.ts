import { describe, it, expect, beforeEach } from "vitest"
import { createPinia, setActivePinia } from "pinia"
import { useFilterStore } from "./filter"

describe("filter store", () => {
    beforeEach(() => {
        setActivePinia(createPinia())
    })

    it("starts with zero counters and no enabled toggles", () => {
        const store = useFilterStore()

        expect(store.filters).toEqual({})
        expect(store.enabledFilters).toEqual([])
    })

    it("accumulates deltas for known counters", () => {
        const store = useFilterStore()

        store.changeFilter("unread", 5)
        store.changeFilter("unread", 3)
        store.changeFilter("unread", -2)

        expect(store.filters.unread).toBe(6)
        expect(store.filters.read).toBeUndefined()
    })

    it("initialises unknown counters before adding to them", () => {
        const store = useFilterStore()

        store.changeFilter("origin_file_app.log", 2)
        store.changeFilter("origin_na", 1)

        expect(store.filters["origin_file_app.log"]).toBe(2)
        expect(store.filters.origin_na).toBe(1)
    })

    it("supports negative deltas on a fresh counter", () => {
        const store = useFilterStore()

        store.changeFilter("starred", -1)

        expect(store.filters.starred).toBe(-1)
    })

    it("reset only clears counters, not the toggles", () => {
        const store = useFilterStore()
        store.changeFilter("origin_na", 3)
        store.toggleFilter("origin_na")

        store.reset()

        expect(store.filters.origin_na).toBeUndefined()
        expect(store.enabledFilters).toEqual(["origin_na"])
    })

    it("toggles filters on and off", () => {
        const store = useFilterStore()

        store.toggleFilter("starred")
        expect(store.enabledFilters).toEqual(["starred"])

        store.toggleFilter("starred")
        expect(store.enabledFilters).toEqual([])
    })

    it("lists every enabled filter", () => {
        const store = useFilterStore()

        store.toggleFilter("origin_source_pm2")
        store.toggleFilter("origin_source_nginx")

        expect(store.enabledFilters.sort()).toEqual(["origin_source_nginx", "origin_source_pm2"])
    })

    it("resetToggles clears every toggle but keeps the counters", () => {
        const store = useFilterStore()
        store.toggleFilter("origin_na")
        store.toggleFilter("origin_file_app.log")
        store.changeFilter("origin_na", 7)

        store.resetToggles()

        expect(store.enabledFilters).toEqual([])
        expect(store.filters.origin_na).toBe(7)
    })
})
