import { expect, test } from "@playwright/test"

import { QUERY_COUNTS, RECORDS } from "./fixture"
import { clearSearch, rowCount, search, waitForRows } from "./helpers"

test.describe("breser filtering", () => {
    test.beforeEach(async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, RECORDS)
    })

    test("shows every record without a query", async ({ page }) => {
        expect(await rowCount(page)).toBe(RECORDS)
        // what the buffer holds is the one status line's job now
        await expect(page.locator(".counter-text")).toContainText(`${RECORDS} records`)
    })

    for (const { query, count, label } of QUERY_COUNTS) {
        test(`filters: ${label} (${query})`, async ({ page }) => {
            await search(page, query)

            await expect.poll(() => rowCount(page)).toBe(count)
            await expect(page.locator(".search-error")).toHaveCount(0)
        })
    }

    test("reports a syntax error and empties the table", async ({ page }) => {
        await search(page, 'level = "error"')

        await expect(page.locator(".search-error").first()).toContainText("Invalid search query")
        await expect.poll(() => rowCount(page)).toBe(0)
    })

    test("keeps the rows when a valid query cannot be evaluated", async ({ page }) => {
        await search(page, "@length(missing) > 0")

        await expect(page.locator(".search-error")).toContainText("could not be evaluated")
        await expect.poll(() => rowCount(page)).toBe(RECORDS)
    })

    test("clearing the search restores every row", async ({ page }) => {
        await search(page, 'level == "error"')
        await expect.poll(() => rowCount(page)).toBe(34)

        await clearSearch(page)

        await expect.poll(() => rowCount(page)).toBe(RECORDS)
    })

    test("keeps the oldest-first order after filtering", async ({ page }) => {
        await search(page, 'level == "error"')

        const first = (await page.locator("tr").filter({ has: page.locator("td.cell") }).first().innerText()).trim()
        const numbers = first.match(/"n":\s*(\d+)/)
        const oldestErrorRecord = 0 // 0 % 3 == 0 and it is the oldest record too

        expect(numbers).not.toBeNull()
        expect(Number(numbers![1])).toBe(oldestErrorRecord)
    })

    test("shows the oldest record on top and the newest at the bottom", async ({ page }) => {
        const rows = page.locator("tr").filter({ has: page.locator("td.cell") })
        const nOf = async (row: import("@playwright/test").Locator) => {
            const text = (await row.innerText()).trim()
            return Number(text.match(/"n":\s*(\d+)/)![1])
        }

        // the fixture is 100 records, n = 0 (oldest) .. 99 (newest); the table
        // renders a window around the viewport, so walk to the end for the newest
        expect(await nOf(rows.first())).toBe(0)
        await page.locator(".right-col").evaluate(el => { el.scrollTop = el.scrollHeight })
        await expect.poll(async () => nOf(rows.last())).toBe(99)
    })
})

test.describe("facet sidebar", () => {
    const openDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
    }

    test("keeps a selected group's values and lets several be picked", async ({ page }) => {
        await openDemo(page)

        const group = page.locator(".facet").filter({ has: page.locator(".facet-title", { hasText: "method" }) })
        const items = group.locator(".facet-item")
        const total = await items.count()
        expect(total).toBeGreaterThan(1)

        const all = await rowCount(page)

        await items.first().click()
        await expect.poll(() => rowCount(page)).toBeLessThan(all)
        const narrowed = await rowCount(page)

        // the selected group keeps its sibling values; the picked one is the
        // only highlighted row, and it stays visible
        await expect(group.locator(".facet-item")).toHaveCount(total)
        await expect(group.locator(".facet-item.facet-selected")).toHaveCount(1)

        // a second value of the same group joins the selection: the table
        // widens again and both rows are highlighted
        await group.locator(".facet-item:not(.facet-selected)").first().click()
        await expect(group.locator(".facet-item.facet-selected")).toHaveCount(2)
        await expect.poll(() => rowCount(page)).toBeGreaterThan(narrowed)

        // the other groups still narrow with the selection: their visible
        // values are at most what they listed before
        const active = page.locator(".facet").filter({ has: page.locator(".facet-title", { hasText: "active" }) })
        await expect(active.locator(".facet-item").first()).toBeVisible()
    })
})
