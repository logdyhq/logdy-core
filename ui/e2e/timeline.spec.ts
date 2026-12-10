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

        const bars = page.locator(".timeline-bar")
        await expect(bars).toHaveCount(60)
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
