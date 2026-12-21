// Captures the 4 load-sources-modal design variants (design/load-sources-modal/variants.html)
// at 1440x900 — the viewport the product screenshots are taken at.
import { chromium } from "@playwright/test"
import { mkdirSync } from "node:fs"
import { dirname, resolve } from "node:path"
import { fileURLToPath } from "node:url"

const here = dirname(fileURLToPath(import.meta.url))
const html = resolve(here, "../../design/load-sources-modal/variants.html")
const out = resolve(here, "../../design/load-sources-modal/screenshots")
mkdirSync(out, { recursive: true })

const browser = await chromium.launch()
const page = await browser.newPage({ viewport: { width: 1440, height: 900 } })

for (const variant of ["A", "B", "C", "D"]) {
    for (const step of [1, 2]) {
        await page.goto(`file://${html}?variant=${variant}&step=${step}`)
        await page.evaluate(() => document.fonts.ready)
        await page.waitForTimeout(120)
        await page.screenshot({ path: resolve(out, `variant-${variant.toLowerCase()}-step${step}.png`) })
        console.log("captured", variant, step)
    }
}

await browser.close()
