import { expect, test } from "@playwright/test"

import { rowCount, waitForRows } from "./helpers"

test.describe("toolbar", () => {
    test("offers the timeframe as a labelled, visible control", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 0)

        const chip = page.locator(".timeframe-chip")
        await expect(chip).toBeVisible()
        await expect(chip).toContainText("All time")
    })

    test("applying a timeframe filters the whole buffer, not just the page", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 0)

        const request = page.waitForRequest(url =>
            url.url().includes("/api/v1/records") && url.url().includes("q="),
        )

        await page.locator(".timeframe-chip").click()
        await page.getByRole("button", { name: "Past 15 minutes" }).click()

        const filtered = await request
        const params = new URLSearchParams(filtered.url().split("?")[1])
        expect(params.get("q")).toContain("ts >= ")

        await expect(page.locator(".timeframe-chip")).toHaveClass(/active/)
        await expect(page.locator(".timeframe-chip")).toContainText("now")

        // the click that applied it is the only one needed: no Submit
        await expect.poll(() => rowCount(page)).toBeGreaterThan(0)
    })

    test("clearing the timeframe asks for the whole buffer again", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 0)

        await page.locator(".timeframe-chip").click()
        await page.getByRole("button", { name: "Past 5 minutes" }).click()
        await expect(page.locator(".timeframe-chip")).toHaveClass(/active/)

        const request = page.waitForRequest(url => {
            if (!url.url().includes("/api/v1/records")) {
                return false
            }
            return new URLSearchParams(url.url().split("?")[1]).get("q") === null
        })

        await page.locator(".timeframe-clear").click()
        await request

        await expect(page.locator(".timeframe-chip")).toContainText("All time")
        await expect(page.locator(".timeframe-chip")).not.toHaveClass(/active/)
    })

    test("the buffer-era controls are gone", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 0)

        // "load logs" browsed the client buffer, "clear all" emptied it: the
        // process owns both now
        await expect(page.locator('.ctrl-btn[title*="Load logs"]')).toHaveCount(0)
        await expect(page.locator('.ctrl-btn[title*="Clear all"]')).toHaveCount(0)

        // read/unread/marked were driven by the client buffer too
        await expect(page.locator(".facet-item", { hasText: "Unread" })).toHaveCount(0)
        await expect(page.locator(".facet-item", { hasText: "Marked" })).toHaveCount(0)
    })
})

test.describe("paging the window", () => {
    test("says what the read cost instead of how much was kept", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 200)

        const label = await page.innerText(".scan-status")

        expect(label).toMatch(/^scanned [\d,]+ in (<0\.01 s|\d+\.\d{2} s)$/)
        expect(label).not.toContain("shown")
    })

    test("load older appends the window before this one", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 200)

        await expect(page.locator(".load-more.bottom")).toBeVisible()
        await expect(page.locator(".load-more.top")).toHaveCount(0)

        await page.locator(".load-more.bottom").click()

        await expect.poll(() => rowCount(page)).toBe(400)
        // and now there is something newer than what is on screen
        await expect(page.locator(".load-more.top")).toBeVisible()
    })

    test("load newer brings the window back towards now", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 200)

        await page.locator(".load-more.bottom").click()
        await expect.poll(() => rowCount(page)).toBe(400)

        await page.locator(".load-more.top").click()

        // the head disappears once the window reaches the newest records, and the
        // rows only ever grow: newer ones are added, none are dropped
        await expect.poll(() => rowCount(page)).toBeGreaterThan(400)
        await expect(page.locator(".load-more.top")).toHaveCount(0)
    })
})
