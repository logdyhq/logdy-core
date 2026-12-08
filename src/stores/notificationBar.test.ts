// @vitest-environment jsdom
import { describe, it, expect, beforeEach, vi } from "vitest"
import { createPinia, setActivePinia } from "pinia"
import { useNotificationBarStore } from "./notificationBar"
import type { UpdateResponse } from "../store"

const { mainStore } = vi.hoisted(() => ({
    mainStore: { initSettings: undefined as any },
}))

vi.mock("../store", () => ({
    useMainStore: () => mainStore,
}))

const DAY = 1000 * 3600 * 24

const updateResponse = (overrides: Partial<UpdateResponse> = {}): UpdateResponse => ({
    checked: true,
    local_version: "0.19.0",
    current_version: "0.20.0",
    current_version_published: "2026-12-01",
    download_link: "https://example.com/download",
    blog_link: "",
    excerpt: "new release",
    ...overrides,
}) as UpdateResponse

const setUpdateVersion = (overrides: Partial<UpdateResponse> = {}) => {
    mainStore.initSettings = {
        updateVersion: updateResponse(overrides),
    }
}

describe("notification bar store", () => {
    beforeEach(() => {
        setActivePinia(createPinia())
        localStorage.clear()
        mainStore.initSettings = undefined
    })

    it("does not display when the version check was not performed", () => {
        setUpdateVersion({ checked: false })
        const store = useNotificationBarStore()

        store.processNotification(updateResponse({ checked: false }))

        expect(store.display).toBe(false)
    })

    it("does not display when local and current versions match", () => {
        setUpdateVersion({ current_version: "0.19.0", local_version: "0.19.0" })
        const store = useNotificationBarStore()

        store.processNotification(updateResponse())

        expect(store.display).toBe(false)
    })

    it("displays when a newer version is available", () => {
        setUpdateVersion()
        const store = useNotificationBarStore()

        store.processNotification(updateResponse())

        expect(store.display).toBe(true)
        expect(store.updateResponse?.current_version).toBe("0.20.0")
    })

    it("stays hidden when the version was already acknowledged", () => {
        setUpdateVersion()
        localStorage.setItem("logdy_common_main_id", JSON.stringify({ updateBarVersionSeen: "0.20.0" }))

        const store = useNotificationBarStore()
        store.processNotification(updateResponse())

        expect(store.display).toBe(false)
    })

    it("stays hidden while the remind-later window is open", () => {
        setUpdateVersion()
        localStorage.setItem("logdy_common_main_id", JSON.stringify({ updateBarShowAfter: Date.now() + DAY }))

        const store = useNotificationBarStore()
        store.processNotification(updateResponse())

        expect(store.display).toBe(false)
    })

    it("displays again once the remind-later window expired", () => {
        setUpdateVersion()
        localStorage.setItem("logdy_common_main_id", JSON.stringify({ updateBarShowAfter: Date.now() - 1000 }))

        const store = useNotificationBarStore()
        store.processNotification(updateResponse())

        expect(store.display).toBe(true)
    })

    it("hide() acknowledges the version and closes the bar", () => {
        setUpdateVersion()
        const store = useNotificationBarStore()
        store.processNotification(updateResponse())

        store.hide()

        expect(store.display).toBe(false)
        const stored = JSON.parse(localStorage.getItem("logdy_common_main_id")!)
        expect(stored.updateBarVersionSeen).toBe("0.20.0")
        expect(stored.updateBarShowAfter).toBeUndefined()
    })

    it("remindLater() postpones the bar for three days", () => {
        setUpdateVersion()
        const store = useNotificationBarStore()
        store.processNotification(updateResponse())

        const before = Date.now()
        store.remindLater()

        expect(store.display).toBe(false)
        const stored = JSON.parse(localStorage.getItem("logdy_common_main_id")!)
        expect(stored.updateBarShowAfter).toBeGreaterThanOrEqual(before + 3 * DAY)
        expect(stored.updateBarShowAfter).toBeLessThan(before + 3 * DAY + 60_000)
    })
})
