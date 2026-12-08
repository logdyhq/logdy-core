import { describe, it, expect } from "vitest"
import { formatThousands, getUrlParam, hashStringToRgb, pageTitle } from "./utils"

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

describe("formatThousands", () => {
    it("groups digits in threes", () => {
        expect(formatThousands(0)).toBe("0")
        expect(formatThousands(999)).toBe("999")
        expect(formatThousands(1000)).toBe("1,000")
        expect(formatThousands(1234567)).toBe("1,234,567")
    })
})

describe("getUrlParam", () => {
    it("reads a query parameter", () => {
        expect(getUrlParam("?demo_mode=1&x=y", "demo_mode")).toBe("1")
        expect(getUrlParam("?demo_mode=1&x=y", "x")).toBe("y")
    })

    it("returns null for a missing parameter", () => {
        expect(getUrlParam("?a=1", "b")).toBeNull()
        expect(getUrlParam("", "a")).toBeNull()
    })

    it("decodes encoded values", () => {
        expect(getUrlParam("?query=exists%28data.error%29", "query")).toBe("exists(data.error)")
    })
})

describe("hashStringToRgb", () => {
    it("returns a stable hex colour with the opacity suffix", () => {
        const colour = hashStringToRgb("request-1", 40)

        expect(colour).toMatch(/^#[0-9a-f]{6}40$/)
        expect(hashStringToRgb("request-1", 40)).toBe(colour)
    })

    it("gives different values different colours", () => {
        expect(hashStringToRgb("a", 10)).not.toBe(hashStringToRgb("b", 10))
    })

    it("reflects the requested opacity", () => {
        expect(hashStringToRgb("a", 10).endsWith("10")).toBe(true)
        expect(hashStringToRgb("a", 99).endsWith("99")).toBe(true)
    })
})
