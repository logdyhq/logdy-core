// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vitest"

import { themeHandler } from "./theme"

// The system preference the fake matchMedia reports, and who is watching it.
let systemDark = false
let watchers: Array<(event: { matches: boolean }) => void> = []

const setSystem = (dark: boolean) => {
    systemDark = dark
    for (const watcher of watchers) {
        watcher({ matches: dark })
    }
}

beforeEach(() => {
    localStorage.clear()
    document.body.className = ""
    watchers = []
    systemDark = false

    window.matchMedia = vi.fn((query: string) => ({
        matches: query.includes("dark") ? systemDark : !systemDark,
        media: query,
        onchange: null,
        addEventListener: (_event: string, listener: (event: { matches: boolean }) => void) => {
            watchers.push(listener)
        },
        removeEventListener: () => {},
        addListener: () => {},
        removeListener: () => {},
        dispatchEvent: () => false,
    })) as unknown as typeof window.matchMedia
})

describe("the theme", () => {
    it("starts from the system preference when nothing was chosen", () => {
        systemDark = true
        themeHandler.initTheme()

        expect(themeHandler.theme.value).toBe("dark")
        expect(document.body.classList.contains("dark")).toBe(true)
        expect(document.body.getAttribute("data-theme")).toBe("dark")
        // following the system is not a choice: nothing is stored
        expect(localStorage.getItem("theme")).toBeNull()
    })

    it("follows the system while no choice has been made", () => {
        themeHandler.initTheme()
        expect(themeHandler.theme.value).toBe("light")

        setSystem(true)
        expect(themeHandler.theme.value).toBe("dark")
        expect(document.body.classList.contains("light")).toBe(false)
    })

    it("remembers a chosen theme and stops following the system", () => {
        themeHandler.initTheme()
        themeHandler.toggleTheme()

        expect(themeHandler.theme.value).toBe("dark")
        expect(localStorage.getItem("theme")).toBe("dark")

        setSystem(false)
        expect(themeHandler.theme.value).toBe("dark")
    })

    it("restores the remembered choice on the next visit", () => {
        localStorage.setItem("theme", "dark")
        systemDark = false

        themeHandler.initTheme()

        expect(themeHandler.theme.value).toBe("dark")
        expect(document.body.classList.contains("dark")).toBe(true)
    })
})
