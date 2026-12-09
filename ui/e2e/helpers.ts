import { expect, type Page } from "@playwright/test"

/** Waits for the app to render its first rows. */
export const waitForRows = async (page: Page, expected: number) => {
    await expect.poll(async () => rowCount(page), { timeout: 30_000 }).toBeGreaterThan(0)
    if (expected > 0) {
        await expect.poll(async () => rowCount(page)).toBe(expected)
    }
}

/** The number of rows the UI is currently showing. */
export const rowCount = async (page: Page): Promise<number> => {
    const text = await page.innerText("body")
    const match = text.match(/([\d,]+) shown/)

    return match ? Number(match[1].replace(/,/g, "")) : -1
}

/** How many records the backend examined for the current window. */
export const scannedCount = async (page: Page): Promise<number> => {
    const text = await page.innerText("body")
    const match = text.match(/([\d,]+) scanned/)

    return match ? Number(match[1].replace(/,/g, "")) : -1
}

/** Types a query into the search bar and presses Enter, like a user would. */
export const search = async (page: Page, query: string) => {
    const input = page.locator("#searchbar-query")
    await input.fill(query)
    await input.press("Enter")
}

export const clearSearch = async (page: Page) => {
    const input = page.locator("#searchbar-query")
    await input.fill("")
    await input.press("Enter")
}

export const cellTexts = async (page: Page): Promise<string[][]> => {
    const rows = page.locator("tr").filter({ has: page.locator("td.cell") })

    return rows.evaluateAll(trs =>
        trs.map(tr => Array.from(tr.querySelectorAll("td.cell")).map(td => td.textContent?.trim() ?? "")),
    )
}
