import { expect, test } from "@playwright/test"

import { rowCount, search, waitForRows } from "./helpers"

test.describe("several tabs at once", () => {
    test("each tab is its own view over the shared buffer", async ({ page, context }) => {
        await page.goto("/")
        await waitForRows(page, 0)
        const firstRows = await rowCount(page)

        const second = await context.newPage()
        await second.goto("/")
        await waitForRows(second, 0)

        // The legacy "we do not support multiple tabs" modal is gone. Its old
        // cross-tab ping loop fired every 5s, so this wait is enough for it to
        // have reared its head if any of it survived.
        await second.waitForTimeout(6000)
        await expect(page.getByText(/do not support multiple tabs/)).toHaveCount(0)
        await expect(second.getByText(/do not support multiple tabs/)).toHaveCount(0)

        // both tabs read the same buffer
        expect(await rowCount(second)).toBe(firstRows)

        // the query is per tab: filtering one leaves the other alone
        await search(page, 'level == "error"')
        await expect.poll(() => rowCount(page)).toBeGreaterThan(0)
        await expect.poll(() => rowCount(page)).toBeLessThan(firstRows)
        expect(await rowCount(second)).toBe(firstRows)

        // and so are row marks: starring in one tab is invisible in the other
        await page.locator("tr.row .mark").first().click()
        const starred = (p: typeof page) =>
            p.locator(".filter-item:has(.facet-label:text-is('Starred')) .facet-val").innerText()
        await expect.poll(() => starred(page)).toBe("1")
        expect(await starred(second)).toBe("0")
    })
})
