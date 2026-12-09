import { expect, test } from "@playwright/test"

import { RECORDS } from "./fixture"
import { cellTexts, waitForRows } from "./helpers"

test.describe("server-rendered columns and middlewares", () => {
    test("renders the column the Go process computed", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, RECORDS)

        const [firstRow] = await cellTexts(page)

        // the column handler returns FROM_SERVER when it runs in Go and
        // FROM_BROWSER when it runs in the browser
        expect(firstRow[1]).toBe("FROM_SERVER")
    })

    test("applies the middleware exactly once", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, RECORDS)

        const [firstRow] = await cellTexts(page)

        expect(firstRow[0]).toMatch(/^MW:\{/)
        expect(firstRow[0].match(/MW:/g)).toHaveLength(1)
    })
})
