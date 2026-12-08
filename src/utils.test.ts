import { describe, it, expect } from "vitest"
import { pageTitle } from "./utils"

describe("pageTitle", () => {
    it("uses the configured title", () => {
        expect(pageTitle("payments-api logs")).toBe("payments-api logs")
    })

    it("trims whitespace", () => {
        expect(pageTitle("  staging  ")).toBe("staging")
    })

    it("falls back to the default title when nothing is configured", () => {
        expect(pageTitle()).toBe("Logdy")
        expect(pageTitle("")).toBe("Logdy")
        expect(pageTitle("   ")).toBe("Logdy")
        expect(pageTitle(null)).toBe("Logdy")
        expect(pageTitle(undefined)).toBe("Logdy")
    })
})
