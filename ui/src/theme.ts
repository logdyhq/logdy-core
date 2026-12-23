import { ref } from "vue"

type ThemeValue = "light" | "dark"

const theme = ref<ThemeValue>("light")

/** The theme the user picked, or null when the theme still follows the system. */
const stored = (): ThemeValue | null => {
    try {
        const value = localStorage.getItem("theme")

        return value === "dark" || value === "light" ? value : null
    } catch {
        // a browser that refuses storage just follows the system
        return null
    }
}

const systemTheme = (): ThemeValue =>
    typeof window !== "undefined" && window.matchMedia?.("(prefers-color-scheme: dark)").matches
        ? "dark"
        : "light"

/** Paints one theme: the token sets live behind the body's class. */
const apply = (value: ThemeValue) => {
    theme.value = value
    document.body.classList.toggle("dark", value === "dark")
    document.body.classList.toggle("light", value === "light")
    document.body.setAttribute("data-theme", value)
}

/** Sets the theme and remembers the choice (the toggle uses this). */
const setTheme = (value: ThemeValue) => {
    apply(value)
    try {
        localStorage.setItem("theme", value)
    } catch {
        // the theme still changes for this page
    }
}

const initTheme = () => {
    const chosen = stored()
    apply(chosen ?? systemTheme())

    // with no choice made yet, the theme follows the system when it changes;
    // picking one stops the following (the choice wins from then on)
    if (typeof window === "undefined") {
        return
    }

    const dark = window.matchMedia?.("(prefers-color-scheme: dark)")
    dark?.addEventListener?.("change", event => {
        if (stored() === null) {
            apply(event.matches ? "dark" : "light")
        }
    })
}

const toggleTheme = () => setTheme(theme.value === "dark" ? "light" : "dark")

export const themeHandler = {
    theme, toggleTheme, initTheme, setTheme,
}
