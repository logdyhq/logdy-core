import { expect, test } from "@playwright/test"

import { renderedRowCount, rowCount, search, waitForRows } from "./helpers"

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
    /** Opens the demo with the stream stopped, so the dataset holds still. */
    const openDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
    }

    test("says what the read cost instead of how much was kept", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)

        const label = await page.innerText(".scan-status")

        expect(label).toMatch(/^scanned [\d,]+ in (<0\.01 s|\d+\.\d{2} s)$/)
        expect(label).not.toContain("shown")
    })

    test("load older appends the window before this one", async ({ page }) => {
        await openDemo(page)

        await expect(page.locator(".load-more.bottom")).toBeVisible()

        await page.locator(".load-more.bottom").click()

        await expect.poll(() => rowCount(page)).toBe(1000)
    })

    test("load newer brings the window back towards now", async ({ page }) => {
        await openDemo(page)

        await page.locator(".load-more.bottom").click()
        await expect.poll(() => rowCount(page)).toBe(1000)

        // new records arrive while the user is looking at older ones
        await page.getByRole("button", { name: "Add 100 messages" }).click()
        await expect(page.locator(".load-more.top")).toBeVisible()

        const before = await rowCount(page)
        await page.locator(".load-more.top").click()

        // the rows only ever grow: newer ones are added, none are dropped
        await expect.poll(() => rowCount(page)).toBeGreaterThan(before)
    })
})

test.describe("the visible window", () => {
    /** Opens the demo with the stream stopped, so the dataset holds still. */
    const openDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
    }

    const selectWide = async (page: import("@playwright/test").Page) => {
        const chart = (await page.locator(".timeline").boundingBox())!
        const y = chart.y + chart.height * 0.42

        await page.mouse.move(chart.x + chart.width * 0.1, y)
        await page.mouse.down()
        await page.mouse.move(chart.x + chart.width * 0.7, y, { steps: 8 })
        await page.mouse.up()
    }

    test("marks the part of the window the table is showing", async ({ page }) => {
        await openDemo(page)

        // nothing selected: the whole chart is the window, nothing to mark
        await expect(page.locator(".timeline-loaded")).toHaveCount(0)

        await selectWide(page)

        const strip = page.locator(".timeline-loaded")
        await expect(strip).toHaveCount(1)

        // it sits inside the selection, and it is narrower than it
        const stripBox = (await strip.boundingBox())!
        const bandBox = (await page.locator(".timeline-selection").boundingBox())!

        expect(stripBox.width).toBeLessThan(bandBox.width)
        expect(stripBox.x).toBeGreaterThanOrEqual(bandBox.x - 1)
        expect(stripBox.x + stripBox.width).toBeLessThanOrEqual(bandBox.x + bandBox.width + 1)
    })

    test("dragging the strip walks the page back through the window", async ({ page }) => {
        await openDemo(page)
        await selectWide(page)

        const strip = (await page.locator(".timeline-loaded").boundingBox())!
        const firstRow = await page.locator("tr.row").first().innerText()

        await page.mouse.move(strip.x + strip.width / 2, strip.y + strip.height / 2)
        await page.mouse.down()
        await page.mouse.move(strip.x + strip.width / 2 - 180, strip.y + strip.height / 2, { steps: 8 })
        await page.mouse.up()

        // a different page of records, from earlier in the window
        await expect.poll(async () => page.locator("tr.row").first().innerText()).not.toBe(firstRow)

        const moved = (await page.locator(".timeline-loaded").boundingBox())!
        expect(moved.x).toBeLessThan(strip.x)
    })

    test("scrolling loads more rows and keeps the DOM small", async ({ page }) => {
        await openDemo(page)

        await expect.poll(() => rowCount(page)).toBe(500)
        // a virtual list renders a screenful, not the whole window
        expect(await renderedRowCount(page)).toBeLessThan(120)

        const scroll = page.locator(".right-col")
        const before = await scroll.evaluate(el => el.scrollHeight)

        for (let i = 0; i < 4; i++) {
            await scroll.evaluate(el => { el.scrollTop = el.scrollHeight })
            await expect.poll(() => rowCount(page)).toBeGreaterThan(500)
            await page.waitForTimeout(300)
        }

        // the window grew in the direction of the scroll, and the table scrolls
        expect(await rowCount(page)).toBeGreaterThan(500)
        expect(await scroll.evaluate(el => el.scrollHeight)).toBeGreaterThan(before)
        expect(await renderedRowCount(page)).toBeLessThan(120)
    })
})

test.describe("the strip measures records, not time", () => {
    test("marks the rows on screen and follows the scroll", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()

        const chart = (await page.locator(".timeline").boundingBox())!
        const y = chart.y + chart.height * 0.45

        await page.mouse.move(chart.x + chart.width * 0.1, y)
        await page.mouse.down()
        await page.mouse.move(chart.x + chart.width * 0.7, y, { steps: 8 })
        await page.mouse.up()

        const strip = page.locator(".timeline-loaded")
        await expect(strip).toHaveCount(1)

        const stripBox = (await strip.boundingBox())!
        const bandBox = (await page.locator(".timeline-selection").boundingBox())!

        // hover says exactly what is in the viewport
        await page.mouse.move(stripBox.x + stripBox.width / 2, stripBox.y + stripBox.height / 2)
        const label = await page.locator(".timeline-loaded-label").innerText()
        expect(label).toContain("currently in viewport")

        const match = label.match(/([\d,]+) of ~([\d,]+) rows/)
        expect(match).not.toBeNull()
        // what is on screen is a small sliver of the window
        expect(Number(match![1].replace(/,/g, ""))).toBeLessThan(Number(match![2].replace(/,/g, "")))
        expect(stripBox.width).toBeLessThan(bandBox.width)

        // scrolling moves the mark
        await page.locator(".right-col").evaluate(el => { el.scrollTop += 1500 })
        await expect.poll(async () => (await strip.boundingBox())!.x).not.toBe(stripBox.x)
    })
})
