// @vitest-environment jsdom
import { beforeEach, describe, expect, it } from "vitest"
import { createPinia, setActivePinia } from "pinia"

import { useMainStore } from "./store"

/**
 * `?embed` is how logdy.dev frames the UI: the demo controls are not rendered, so
 * the visitor lands straight on the search bar. The flag is read from the URL at
 * store creation, which is why each case re-creates the pinia instance.
 */
describe("embed mode", () => {
    beforeEach(() => {
        window.history.replaceState({}, "", "/")
    })

    it("is off by default", () => {
        setActivePinia(createPinia())
        expect(useMainStore().embedMode).toBe(false)
    })

    it("is on when the URL asks for it", () => {
        window.history.replaceState({}, "", "/?embed=1")
        setActivePinia(createPinia())
        expect(useMainStore().embedMode).toBe(true)
    })

    it("does not turn demo mode off", () => {
        window.history.replaceState({}, "", "/?demo&embed=1")
        setActivePinia(createPinia())
        const store = useMainStore()
        expect(store.demoMode).toBe(true)
        expect(store.embedMode).toBe(true)
    })
})
