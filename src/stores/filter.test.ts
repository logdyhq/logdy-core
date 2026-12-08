import { describe, it, expect, beforeEach } from "vitest"
import { createPinia, setActivePinia } from "pinia"
import { useFilterStore } from "./filter"

describe("filter store", () => {
    beforeEach(() => {
        setActivePinia(createPinia())
    })

    it("starts with zero counters and no enabled toggles", () => {
        const store = useFilterStore()

        expect(store.filters).toEqual({ read: 0, starred: 0, unread: 0 })
        expect(store.enabledFilters).toEqual([])
    })

    it("accumulates deltas for known counters", () => {
        const store = useFilterStore()

        store.changeFilter("unread", 5)
        store.changeFilter("unread", 3)
        store.changeFilter("unread", -2)

        expect(store.filters.unread).toBe(6)
        expect(store.filters.read).toBe(0)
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
        store.changeFilter("read", 3)
        store.toggleFilter("read")

        store.reset()

        expect(store.filters.read).toBe(0)
        expect(store.enabledFilters).toEqual(["read"])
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

        store.toggleFilter("read")
        store.toggleFilter("unread")

        expect(store.enabledFilters.sort()).toEqual(["read", "unread"])
    })

    it("resetToggles clears every toggle but keeps the counters", () => {
        const store = useFilterStore()
        store.toggleFilter("read")
        store.toggleFilter("starred")
        store.changeFilter("read", 7)

        store.resetToggles()

        expect(store.enabledFilters).toEqual([])
        expect(store.filters.read).toBe(7)
    })
})
