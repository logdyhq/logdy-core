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
        // what the buffer holds is the buffer stats' job now
        await expect(page.locator(".buffer-stats")).toContainText(`${RECORDS} records`)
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

    test("keeps the newest-first order after filtering", async ({ page }) => {
        await search(page, 'level == "error"')

        const first = (await page.locator("tr").filter({ has: page.locator("td.cell") }).first().innerText()).trim()
        const numbers = first.match(/"n":\s*(\d+)/)
        const highestErrorRecord = 99 // 99 % 3 == 0 and it is the newest record too

        expect(numbers).not.toBeNull()
        expect(Number(numbers![1])).toBe(highestErrorRecord)
    })
})
