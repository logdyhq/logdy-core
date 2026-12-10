import { expect, test } from "@playwright/test"

import { RECORDS } from "./fixture"
import { search, waitForRows } from "./helpers"

test.describe("log timeline", () => {
    test.beforeEach(async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 0)
    })

    test("charts the whole buffer, not just the page", async ({ page }) => {
        const chart = page.locator(".timeline")
        await expect(chart).toBeVisible()

        // the page holds 200 rows; the chart counts all 100 fixture records
        await expect(chart).toContainText(`${RECORDS} matching`)

        // the bar count follows the chart width now; see the "bar count" block
        const bars = page.locator(".timeline-bar")
        expect(await bars.count()).toBeGreaterThan(60)
    })

    test("follows the query", async ({ page }) => {
        await search(page, 'level == "error"')

        // the fixture has 34 error records
        await expect(page.locator(".timeline")).toContainText("34 matching")
    })

    test("dragging selects a timeframe", async ({ page }) => {
        const chart = page.locator(".timeline")
        const box = await chart.boundingBox()
        expect(box).not.toBeNull()

        const request = page.waitForRequest(url => {
            if (!url.url().includes("/api/v1/records")) {
                return false
            }
            const params = new URLSearchParams(url.url().split("?")[1])

            return (params.get("q") ?? "").includes("ts >=")
        })

        const y = box!.y + box!.height / 2
        await page.mouse.move(box!.x + box!.width * 0.2, y)
        await page.mouse.down()
        await page.mouse.move(box!.x + box!.width * 0.7, y, { steps: 8 })
        await page.mouse.up()

        const filtered = await request
        const params = new URLSearchParams(filtered.url().split("?")[1])
        const query = params.get("q") ?? ""

        expect(query).toContain("ts >=")
        expect(query).toContain("ts <=")

        // the selection is visible twice: on the chart and in the toolbar chip
        await expect(page.locator(".timeline-selection")).toHaveCount(1)
        await expect(page.locator(".timeframe-chip")).toHaveClass(/active/)
    })

    test("the selection band disappears when the timeframe is cleared", async ({ page }) => {
        const chart = page.locator(".timeline")
        const box = await chart.boundingBox()

        await page.mouse.move(box!.x + box!.width * 0.3, box!.y + box!.height / 2)
        await page.mouse.down()
        await page.mouse.move(box!.x + box!.width * 0.8, box!.y + box!.height / 2, { steps: 8 })
        await page.mouse.up()

        await expect(page.locator(".timeline-selection")).toHaveCount(1)

        await page.locator(".timeframe-clear").click()

        await expect(page.locator(".timeline-selection")).toHaveCount(0)
        await expect(page.locator(".timeframe-chip")).toContainText("All time")
    })
})

test.describe("bar count", () => {
    test("follows the width of the chart by default", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 0)

        const width = (await page.locator(".timeline").boundingBox())!.width
        const bars = await page.locator(".timeline-bar").count()

        // ~8px per bar, so a wide window shows more detail than the old fixed 60
        expect(bars).toBeGreaterThan(60)
        expect(Math.abs(bars - Math.round(width / 8))).toBeLessThanOrEqual(2)
        await expect(page.locator(".timeline-buckets")).toHaveValue("0")
    })

    test("can be pinned and the choice survives a reload", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 0)

        const request = page.waitForRequest(url => {
            if (!url.url().includes("/api/v1/histogram")) {
                return false
            }

            return new URLSearchParams(url.url().split("?")[1]).get("buckets") === "120"
        })

        await page.locator(".timeline-buckets").selectOption("120")
        await request
        await expect(page.locator(".timeline-bar")).toHaveCount(120)

        await page.reload()
        await waitForRows(page, 0)

        await expect(page.locator(".timeline-buckets")).toHaveValue("120")
        await expect(page.locator(".timeline-bar")).toHaveCount(120)
    })

    test("auto restores the width driven count", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 0)

        await page.locator(".timeline-buckets").selectOption("30")
        await expect(page.locator(".timeline-bar")).toHaveCount(30)

        await page.locator(".timeline-buckets").selectOption("0")

        const auto = await page.locator(".timeline-bar").count()
        expect(auto).toBeGreaterThan(30)
    })
})
