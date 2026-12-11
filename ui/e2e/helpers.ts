import { expect, type Page } from "@playwright/test"

/** Waits for the app to render its first rows. */
export const waitForRows = async (page: Page, expected: number) => {
    await expect.poll(async () => rowCount(page), { timeout: 30_000 }).toBeGreaterThan(0)
    if (expected > 0) {
        await expect.poll(async () => rowCount(page)).toBe(expected)
    }
}

/** How many rows the window holds (the table renders only the visible ones). */
export const rowCount = async (page: Page): Promise<number> => {
    const raw = await page.locator("table.table").first().getAttribute("data-rows")

    return raw === null ? -1 : Number(raw)
}

/** How many rows are actually in the DOM (virtualisation check). */
export const renderedRowCount = async (page: Page): Promise<number> => {
    return page.locator(".table tr.row").count()
}

/** How many records the backend examined for the current window. */
export const scannedCount = async (page: Page): Promise<number> => {
    const text = await page.innerText(".scan-status")
    const match = text.match(/scanned ([\d,]+)/)

    return match ? Number(match[1].replace(/,/g, "")) : -1
}

/** The scan summary line: "scanned N in X s". */
export const scanLabel = async (page: Page): Promise<string> => {
    return page.innerText(".scan-status")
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

/** The chart's styled dropdowns: trigger chips plus a teleported menu. */
export type DropdownKind = "buckets" | "group"

export const dropdownTrigger = (page: Page, kind: DropdownKind) =>
    page.locator(".timeline-controls .dropdown-trigger").nth(kind === "buckets" ? 0 : 1)

export const dropdownItems = (page: Page) => page.locator(".dropdown-menu .dropdown-item")

/** Open the dropdown and pick an option by index; picking closes the menu. */
export const selectDropdown = async (page: Page, kind: DropdownKind, index: number) => {
    await dropdownTrigger(page, kind).click()
    await dropdownItems(page).nth(index).click()
    await page.locator(".dropdown-menu").waitFor({ state: "detached" })
}

/** The label of the currently chosen option, as the trigger shows it. */
export const dropdownLabel = async (page: Page, kind: DropdownKind): Promise<string> =>
    (await dropdownTrigger(page, kind).locator("span").first().innerText()).trim()
