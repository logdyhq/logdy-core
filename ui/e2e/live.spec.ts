import { test, expect } from "@playwright/test"
import { startLogdy } from "./app"
import { rowCount } from "./helpers"

test.describe("live updates through the signal socket", () => {
    test("the page listens on ?signal=1, a new line arrives as new_data and the table grows without a reload", async ({ page }) => {
        const app = await startLogdy(["stdin"], ['{"msg":"first"}', '{"msg":"second"}', '{"msg":"third"}'])
        try {
            const socketUrls: string[] = []
            const frames: Array<Record<string, unknown>> = []
            page.on("websocket", ws => {
                socketUrls.push(ws.url())
                ws.on("framereceived", frame => {
                    try {
                        frames.push(JSON.parse(String(frame.payload)) as Record<string, unknown>)
                    } catch {
                        // binary frames are not the JSON protocol
                    }
                })
            })

            await page.goto(app.url)
            await expect.poll(() => rowCount(page), { timeout: 15_000 }).toBe(3)
            await expect.poll(() => socketUrls.length, { timeout: 15_000 }).toBeGreaterThan(0)
            expect(socketUrls.some(url => url.includes("signal=1"))).toBe(true)

            frames.length = 0
            app.write(['{"msg":"fourth"}'])

            await expect.poll(() => rowCount(page), { timeout: 15_000 }).toBe(4)
            expect(frames.some(frame => frame.message_type === "new_data")).toBe(true)
            expect(frames.some(frame => frame.message_type === "log_bulk")).toBe(false)
        } finally {
            app.stop()
        }
    })
})
