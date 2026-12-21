import { test, expect } from "@playwright/test"
import { startLogdy } from "./app"
import { rowCount } from "./helpers"

test.describe("UI password", () => {
    test("the prompt gates the rows; the password unlocks the reads and the signal socket", async ({ page }) => {
        const app = await startLogdy(["--ui-ip", "0.0.0.0", "--ui-pass", "secret", "stdin"], ['{"msg":"hello"}'])
        try {
            const requests: string[] = []
            const socketUrls: string[] = []
            page.on("request", request => requests.push(request.url()))
            page.on("websocket", ws => socketUrls.push(ws.url()))

            await page.goto(app.url)
            await expect(page.locator('input[type="password"]')).toBeVisible({ timeout: 15_000 })

            // a wrong password is rejected and nothing loads
            await page.locator('input[type="password"]').fill("wrong")
            await page.locator('input[type="password"]').press("Enter")
            await expect(page.getByText("Password failed, please try again")).toBeVisible({ timeout: 10_000 })
            // no rows are rendered behind the prompt
            expect(await page.locator("table.table").count()).toBe(0)

            // the right password loads the rows and the UI reads with the password
            await page.locator('input[type="password"]').fill("secret")
            await page.locator('input[type="password"]').press("Enter")
            await expect.poll(() => rowCount(page), { timeout: 15_000 }).toBe(1)
            expect(requests.some(url => url.includes("api/v1/records") && url.includes("password=secret"))).toBe(true)

            // and the live socket connects with the password and the signal flag
            await expect.poll(() => socketUrls.length, { timeout: 15_000 }).toBeGreaterThan(0)
            expect(socketUrls.some(url => url.includes("signal=1") && url.includes("password=secret"))).toBe(true)
        } finally {
            app.stop()
        }
    })
})
