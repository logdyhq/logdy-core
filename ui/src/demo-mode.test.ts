import { describe, expect, it } from "vitest"

import { isDemoMode } from "./demo-mode"

const at = (host: string, search = "") => isDemoMode({ host, search } as Location)

describe("demo mode", () => {
    it("is on for the demo host and both demo parameters", () => {
        expect(at("demo.logdy.dev")).toBe(true)
        expect(at("localhost:8080", "?demo")).toBe(true)
        expect(at("localhost:8080", "?demo_mode=1&embed=1")).toBe(true)
    })

    it("is off for a normal page", () => {
        expect(at("localhost:8080")).toBe(false)
        expect(at("logdy.example.com", "?embed=1")).toBe(false)
        expect(at("mydemo.example.com", "?demolish=1")).toBe(false)
    })
})
