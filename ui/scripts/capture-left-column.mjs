// Captures the left-column status/actions design variants
// (design/left-column-status/variants.html): full 1440x900 shots and a
// hi-res crop of the sidebar for the review page.
import { chromium } from "@playwright/test"
import { mkdirSync } from "node:fs"
import { dirname, resolve } from "node:path"
import { fileURLToPath } from "node:url"

const here = dirname(fileURLToPath(import.meta.url))
const html = resolve(here, "../../design/left-column-status/variants.html")
const out = resolve(here, "../../design/left-column-status/screenshots")
mkdirSync(out, { recursive: true })

const cases = [
    { v: "current", states: ["idle", "busy"] },
    { v: "a", states: ["idle", "busy", "menu"] },
    { v: "b", states: ["idle", "busy", "menu"] },
    { v: "c", states: ["idle", "busy", "menu"] },
    { v: "d", states: ["idle", "busy", "menu"] },
]

const browser = await chromium.launch()
const full = await browser.newPage({ viewport: { width: 1440, height: 900 } })
const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2 })
const zoom = await ctx.newPage()

for (const c of cases) {
    for (const state of c.states) {
        const url = `file://${html}?variant=${c.v}&state=${state}`
        await full.goto(url)
        await full.evaluate(() => document.fonts.ready)
        await full.waitForTimeout(80)
        await full.screenshot({ path: resolve(out, `full-${c.v}-${state}.png`) })

        await zoom.goto(url)
        await zoom.evaluate(() => document.fonts.ready)
        await zoom.waitForTimeout(80)
        await zoom.screenshot({
            path: resolve(out, `side-${c.v}-${state}.png`),
            clip: { x: 0, y: 44, width: 360, height: 856 },
        })
        console.log("captured", c.v, state)
    }
}

await browser.close()
