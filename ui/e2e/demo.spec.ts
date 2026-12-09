import { expect, test } from "@playwright/test"

import { rowCount, search } from "./helpers"

test.describe("demo mode on demo.logdy.dev", () => {
    test.beforeEach(async ({ page }) => {
        await page.goto("/?demo")
        await expect(page.locator(".demo-bar")).toBeVisible()
        await expect.poll(() => rowCount(page), { timeout: 30_000 }).toBeGreaterThan(0)
    })

    test("offers example queries and every one of them matches rows", async ({ page }) => {
        const chips = page.locator(".demo-bar button.example")
        await expect(chips.first()).toBeVisible()

        const count = await chips.count()
        expect(count).toBeGreaterThanOrEqual(3)

        for (let index = 0; index < count; index++) {
            const chip = chips.nth(index)
            const query = (await chip.getAttribute("title")) ?? ""

            await chip.click()

            await expect(page.locator("#searchbar-query")).toHaveValue(query)
            await expect
                .poll(() => rowCount(page), { message: `example ${query} matched nothing` })
                .toBeGreaterThan(0)
            await expect(page.locator(".search-error")).toHaveCount(0)
        }
    })

    test("a query typed by hand works the same way", async ({ page }) => {
        await search(page, 'level == "error"')

        await expect.poll(() => rowCount(page)).toBeGreaterThan(0)
        await expect(page.locator(".search-error")).toHaveCount(0)
    })
})

// demo.logdy.dev has no Go process behind it: columns and middlewares have to
// run in the browser. The string mode layout has a middleware that turns the
// piped line into JSON, and a middleware that throws would drop the row, so a
// populated table proves the client-side path ran without a backend.
test.describe("without a backend", () => {
    test("runs the layout middleware in the browser", async ({ page }) => {
        const pageErrors: string[] = []
        page.on("pageerror", error => pageErrors.push(error.message))

        await page.goto("/?demo")
        await expect.poll(() => rowCount(page), { timeout: 30_000 }).toBeGreaterThan(0)

        // string mode ships a middleware that turns the piped line into JSON and
        // sets is_json, which is what puts the search bar into breser mode
        await page.getByRole("button", { name: "Produce string" }).click()
        await expect.poll(() => rowCount(page)).toBeGreaterThan(0)

        await search(page, '@contains(raw, "|")')

        // with the middleware applied the query is evaluated by breser and
        // matches every line; without it the query would take the regex path and
        // match nothing
        await expect.poll(() => rowCount(page)).toBeGreaterThan(0)
        await expect(page.locator(".search-error")).toHaveCount(0)
        expect(pageErrors).toHaveLength(0)
    })
})
