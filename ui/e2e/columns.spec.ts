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

test.describe("resizing the server-rendered columns", () => {
    test("dragging a column's edge moves that edge, not the column's left side", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, RECORDS)

        const content = page.locator("th.column-name", { hasText: "Content" })
        const before = (await content.boundingBox())!

        // grab the header's own right-edge handle and drag it right
        const handle = (await content.locator(".header-border").boundingBox())!
        const cx = handle.x + handle.width / 2
        const cy = handle.y + handle.height / 2
        await page.mouse.move(cx, cy)
        await page.mouse.down()
        for (let i = 1; i <= 6; i++) {
            await page.mouse.move(cx + i * 10, cy, { steps: 2 })
            await page.waitForTimeout(20)
        }
        await page.mouse.up()

        const after = (await content.boundingBox())!
        // the left edge stays where it was and the column gets wider: a
        // stretched table used to let the marker column absorb the width, so
        // the left edge moved left while the right edge stayed put
        expect(Math.round(after.x)).toBe(Math.round(before.x))
        expect(after.width - before.width).toBeGreaterThan(40)
        expect(after.width - before.width).toBeLessThan(80)
    })
})
