import { describe, it, expect, vi } from "vitest"
import { defineEventBus } from "./event_bus"

type Events = {
    "search-update": [value: string]
    "count": [value: number]
}

describe("event bus", () => {
    it("delivers emitted arguments to subscribers", () => {
        const bus = defineEventBus<Events>()
        const handler = vi.fn()

        bus.on("search-update", handler)
        bus.emit("search-update", "hello")

        expect(handler).toHaveBeenCalledWith("hello")
    })

    it("supports multiple subscribers", () => {
        const bus = defineEventBus<Events>()
        const first = vi.fn()
        const second = vi.fn()

        bus.on("count", first)
        bus.on("count", second)
        bus.emit("count", 3)

        expect(first).toHaveBeenCalledWith(3)
        expect(second).toHaveBeenCalledWith(3)
    })

    it("stops delivering after off()", () => {
        const bus = defineEventBus<Events>()
        const handler = vi.fn()

        bus.on("count", handler)
        bus.off("count", handler)
        bus.emit("count", 1)

        expect(handler).not.toHaveBeenCalled()
    })

    it("removes every subscriber of an event when off is called without a callback", () => {
        const bus = defineEventBus<Events>()
        const first = vi.fn()
        const second = vi.fn()

        bus.on("count", first)
        bus.on("count", second)
        bus.off("count")
        bus.emit("count", 1)

        expect(first).not.toHaveBeenCalled()
        expect(second).not.toHaveBeenCalled()
    })

    it("returns an unsubscribe function from on()", () => {
        const bus = defineEventBus<Events>()
        const handler = vi.fn()

        const unsubscribe = bus.on("search-update", handler)
        unsubscribe()
        bus.emit("search-update", "gone")

        expect(handler).not.toHaveBeenCalled()
    })

    it("ignores events without subscribers", () => {
        const bus = defineEventBus<Events>()

        expect(() => bus.emit("count", 1)).not.toThrow()
        expect(() => bus.off("count")).not.toThrow()
    })

    it("keeps events isolated from each other", () => {
        const bus = defineEventBus<Events>()
        const search = vi.fn()
        const count = vi.fn()

        bus.on("search-update", search)
        bus.on("count", count)
        bus.emit("count", 5)

        expect(count).toHaveBeenCalledWith(5)
        expect(search).not.toHaveBeenCalled()
    })
})
