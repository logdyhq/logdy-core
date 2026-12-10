import { expect, test } from "@playwright/test"

import { renderedRowCount, rowCount, search, waitForRows } from "./helpers"

test.describe("toolbar", () => {
    test("offers the timeframe as a labelled, visible control", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 0)

        const chip = page.locator(".timeframe-chip")
        await expect(chip).toBeVisible()
        await expect(chip).toContainText("All time")
    })

    test("applying a timeframe filters the whole buffer, not just the page", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 0)

        const request = page.waitForRequest(url =>
            url.url().includes("/api/v1/records") && url.url().includes("q="),
        )

        await page.locator(".timeframe-chip").click()
        await page.getByRole("button", { name: "Past 15 minutes" }).click()

        const filtered = await request
        const params = new URLSearchParams(filtered.url().split("?")[1])
        expect(params.get("q")).toContain("ts >= ")

        await expect(page.locator(".timeframe-chip")).toHaveClass(/active/)
        await expect(page.locator(".timeframe-chip")).toContainText("now")

        // the click that applied it is the only one needed: no Submit
        await expect.poll(() => rowCount(page)).toBeGreaterThan(0)
    })

    test("clearing the timeframe asks for the whole buffer again", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 0)

        await page.locator(".timeframe-chip").click()
        await page.getByRole("button", { name: "Past 5 minutes" }).click()
        await expect(page.locator(".timeframe-chip")).toHaveClass(/active/)

        const request = page.waitForRequest(url => {
            if (!url.url().includes("/api/v1/records")) {
                return false
            }
            return new URLSearchParams(url.url().split("?")[1]).get("q") === null
        })

        await page.locator(".timeframe-clear").click()
        await request

        await expect(page.locator(".timeframe-chip")).toContainText("All time")
        await expect(page.locator(".timeframe-chip")).not.toHaveClass(/active/)
    })

    test("the buffer-era controls are gone", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 0)

        // "load logs" browsed the client buffer, "clear all" emptied it: the
        // process owns both now
        await expect(page.locator('.ctrl-btn[title*="Load logs"]')).toHaveCount(0)
        await expect(page.locator('.ctrl-btn[title*="Clear all"]')).toHaveCount(0)

        // read/unread/marked were driven by the client buffer too
        await expect(page.locator(".facet-item", { hasText: "Unread" })).toHaveCount(0)
        await expect(page.locator(".facet-item", { hasText: "Marked" })).toHaveCount(0)
    })
})

test.describe("paging the window", () => {
    /** Opens the demo with the stream stopped, so the dataset holds still. */
    const openDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
    }

    test("says what the read cost instead of how much was kept", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)

        const label = await page.innerText(".scan-status")

        expect(label).toMatch(/^scanned [\d,]+ in (<0\.01 s|\d+\.\d{2} s)$/)
        expect(label).not.toContain("shown")
    })

    test("load older appends the window before this one", async ({ page }) => {
        await openDemo(page)

        await expect(page.locator(".load-more.bottom")).toBeVisible()

        await page.locator(".load-more.bottom").click()

        await expect.poll(() => rowCount(page)).toBe(1000)
    })

    test("load newer brings the window back towards now", async ({ page }) => {
        await openDemo(page)

        await page.locator(".load-more.bottom").click()
        await expect.poll(() => rowCount(page)).toBe(1000)

        // new records arrive while the user is looking at older ones
        await page.getByRole("button", { name: "Add 100 messages" }).click()
        await expect(page.locator(".load-more.top")).toBeVisible()

        const before = await rowCount(page)
        await page.locator(".load-more.top").click()

        // the rows only ever grow: newer ones are added, none are dropped
        await expect.poll(() => rowCount(page)).toBeGreaterThan(before)
    })
})

test.describe("the highlighted bars", () => {
    /** Opens the demo with the stream stopped, so the dataset holds still. */
    const openDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
    }

    const selectWide = async (page: import("@playwright/test").Page) => {
        const chart = (await page.locator(".timeline").boundingBox())!
        const y = chart.y + chart.height * 0.45

        await page.mouse.move(chart.x + chart.width * 0.1, y)
        await page.mouse.down()
        await page.mouse.move(chart.x + chart.width * 0.7, y, { steps: 8 })
        await page.mouse.up()
    }

    const activeIndexes = async (page: import("@playwright/test").Page) =>
        page.evaluate(() =>
            [...document.querySelectorAll(".timeline-bar")].flatMap((bar, index) =>
                bar.classList.contains("active") ? [index] : [],
            ),
        )

    test("marks the bars the rows on screen fall into", async ({ page }) => {
        await openDemo(page)
        await selectWide(page)

        const active = await activeIndexes(page)

        expect(active.length).toBeGreaterThan(0)
        // a screenful of rows covers a few buckets, not half the chart
        expect(active.length).toBeLessThan(20)
    })

    test("the highlight follows the scroll", async ({ page }) => {
        await openDemo(page)
        await selectWide(page)

        const before = await activeIndexes(page)

        await page.locator(".right-col").evaluate(el => { el.scrollTop += 2500 })
        await expect.poll(() => activeIndexes(page)).not.toEqual(before)
    })

    test("clicking a bar moves the viewport there", async ({ page }) => {
        await openDemo(page)
        await selectWide(page)

        const firstRow = await page.locator("tr.row").first().innerText()

        // a bar that is actually drawn, somewhere left of the viewport
        const target = await page.evaluate(() => {
            const bars = [...document.querySelectorAll(".timeline-bar")]
            const start = Math.floor(bars.length * 0.25)
            const pick = bars.slice(start, start + 40).find(bar => bar.getBoundingClientRect().height > 6)

            if (!pick) {
                return null
            }

            const box = pick.getBoundingClientRect()

            return { x: box.x + box.width / 2, y: box.y + box.height / 2 }
        })

        expect(target).not.toBeNull()
        await page.mouse.click(target!.x, target!.y)

        await expect.poll(async () => page.locator("tr.row").first().innerText()).not.toBe(firstRow)
    })
})

test.describe("wheel scrolling", () => {
    /** Opens the demo with the stream stopped, so the dataset holds still. */
    const openDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
    }

    const scrollTop = (page: import("@playwright/test").Page) =>
        page.locator(".right-col").evaluate(el => el.scrollTop)

    const wheelAt = async (page: import("@playwright/test").Page, deltaY: number) => {
        const box = (await page.locator(".right-col").boundingBox())!
        await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2)
        await page.mouse.wheel(0, deltaY)
        await page.waitForTimeout(800)
    }

    test("a small tick away from the edges moves a little and stops", async ({ page }) => {
        await openDemo(page)

        const before = await scrollTop(page)
        await wheelAt(page, 120)
        const after = await scrollTop(page)

        // one tick is a small move, not a runaway
        expect(after - before).toBeGreaterThan(0)
        expect(after - before).toBeLessThan(600)

        // and it has stopped: the position is the same a moment later
        const settled = await scrollTop(page)
        await page.waitForTimeout(700)
        expect(await scrollTop(page)).toBe(settled)
    })

    test("a small tick after a jump into the middle moves only a little", async ({ page }) => {
        // the browser's scroll anchoring used to drag the table to the end here,
        // because the virtual list changes the rows above the viewport
        await openDemo(page)

        await page.locator(".right-col").evaluate(el => { el.scrollTop = el.scrollHeight / 2 })
        await page.waitForTimeout(600)

        const before = await scrollTop(page)
        await wheelAt(page, 120)
        const after = await scrollTop(page)

        expect(after - before).toBeGreaterThan(0)
        expect(after - before).toBeLessThan(400)
        expect(await rowCount(page)).toBe(500)
    })

    test("a small tick away from the edges loads nothing", async ({ page }) => {
        await openDemo(page)

        await wheelAt(page, 120)
        await page.waitForTimeout(600)

        expect(await rowCount(page)).toBe(500)
    })

    test("one long gesture at the edge loads one page, not a chain", async ({ page }) => {
        await openDemo(page)

        // one wheel gesture all the way to the bottom: exactly one page is fetched
        await wheelAt(page, 10_000)

        expect(await rowCount(page)).toBe(1000)

        // and the table rests instead of walking through the window by itself
        const settled = await scrollTop(page)
        await page.waitForTimeout(1200)
        expect(await rowCount(page)).toBe(1000)
        expect(await scrollTop(page)).toBe(settled)
    })

    test("scrolling back up after paging loads the newer rows", async ({ page }) => {
        await openDemo(page)

        await wheelAt(page, 10_000)
        expect(await rowCount(page)).toBe(1000)

        const firstRow = await page.locator("tr.row").first().innerText()

        // back to the top of the loaded window, then one tick further up
        await page.locator(".right-col").evaluate(el => { el.scrollTop = 0 })
        await page.waitForTimeout(500)
        await wheelAt(page, -120)

        await expect.poll(async () => page.locator("tr.row").first().innerText()).not.toBe(firstRow)
    })
})

test.describe("facet counts while scrolling", () => {
    /** Opens the demo with the stream stopped, so the dataset holds still. */
    const openDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
    }

    const facetItems = async (page: import("@playwright/test").Page) =>
        page.evaluate(() => [...document.querySelectorAll(".facet-item")].map(item => item.innerText.trim()))

    test("do not change when scrolling loads more records", async ({ page }) => {
        await openDemo(page)

        await expect.poll(async () => (await facetItems(page)).length).toBeGreaterThan(0)
        const before = await facetItems(page)

        // load the window before this one, then the one before that
        const scroll = page.locator(".right-col")
        for (let i = 0; i < 2; i++) {
            await scroll.evaluate(el => { el.scrollTop = el.scrollHeight })
            await page.waitForTimeout(1200)
        }

        expect(await rowCount(page)).toBeGreaterThan(500)
        expect(await facetItems(page)).toEqual(before)
    })

    test("do change when the query changes", async ({ page }) => {
        await openDemo(page)

        await expect.poll(async () => (await facetItems(page)).length).toBeGreaterThan(0)
        const before = await facetItems(page)

        await search(page, 'level == "error"')
        await expect.poll(() => rowCount(page)).toBeGreaterThan(0)

        await expect.poll(async () => facetItems(page)).not.toEqual(before)
    })
})

test.describe("scrolling inside a selected range", () => {
    const openDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
    }

    /** Selects most of the demo window, then clicks a bar in its middle. */
    const jumpIntoTheMiddle = async (page: import("@playwright/test").Page) => {
        const chart = (await page.locator(".timeline").boundingBox())!
        const y = chart.y + chart.height * 0.45

        await page.mouse.move(chart.x + chart.width * 0.05, y)
        await page.mouse.down()
        await page.mouse.move(chart.x + chart.width * 0.75, y, { steps: 8 })
        await page.mouse.up()

        const target = await page.evaluate(() => {
            const bars = [...document.querySelectorAll(".timeline-bar")]
            const centre = Math.floor(bars.length * 0.45)
            const pick = bars.slice(centre - 15, centre + 15).find(bar => bar.getBoundingClientRect().height > 6)

            if (!pick) {
                return null
            }

            const box = pick.getBoundingClientRect()

            return { x: box.x + box.width / 2, y: box.y + box.height / 2 }
        })

        expect(target).not.toBeNull()

        const before = await page.locator("tr.row").first().innerText()
        await page.mouse.click(target!.x, target!.y)
        await expect.poll(async () => page.locator("tr.row").first().innerText()).not.toBe(before)
    }

    const wheel = async (page: import("@playwright/test").Page, deltaY: number) => {
        const box = (await page.locator(".right-col").boundingBox())!
        await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2)
        await page.mouse.wheel(0, deltaY)
        await page.waitForTimeout(600)
    }

    test("scrolling up after a jump loads the newer records", async ({ page }) => {
        await openDemo(page)
        await jumpIntoTheMiddle(page)

        const rowsBefore = await rowCount(page)

        // at the top of the loaded window, one wheel up must fetch what is above
        await wheel(page, -400)

        await expect.poll(() => rowCount(page)).toBeGreaterThan(rowsBefore)
    })

    test("scrolling up from a jump can reach the end of the window", async ({ page }) => {
        await openDemo(page)
        await jumpIntoTheMiddle(page)

        // the demo holds ~1,800 records, so a handful of loads reach the end.
        // Each load prepends rows, so go back to the top before each tick.
        for (let attempt = 0; attempt < 12; attempt++) {
            if ((await page.locator(".load-more.top").innerText()).startsWith("end of window")) {
                return
            }

            await page.locator(".right-col").evaluate(el => { el.scrollTop = 0 })
            await page.waitForTimeout(200)
            await wheel(page, -400)
        }

        expect(await page.locator(".load-more.top").innerText()).toContain("end of window")
    })

    test("scrolling down after a jump loads the older records", async ({ page }) => {
        await openDemo(page)
        await jumpIntoTheMiddle(page)

        const rowsBefore = await rowCount(page)
        await wheel(page, 400)

        await expect.poll(() => rowCount(page)).toBeGreaterThan(rowsBefore)
    })
})

test.describe("the table stays light while scrolling", () => {
    test("renders a screenful no matter how far the window has grown", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()

        const scroll = page.locator(".right-col")

        // pull several windows in, each one bigger than a screen
        for (let i = 0; i < 3; i++) {
            await scroll.evaluate(el => { el.scrollTop = el.scrollHeight })
            await page.waitForTimeout(900)
        }

        expect(await rowCount(page)).toBeGreaterThan(500)
        // the DOM never grows with the window
        expect(await renderedRowCount(page)).toBeLessThan(150)
    })
})

test.describe("the window count and the facets", () => {
    const openDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
    }

    /**
     * The largest facet group total: a facet whose values cover every matching
     * record sums to the window's record count.
     */
    const biggestFacetTotal = async (page: import("@playwright/test").Page) =>
        page.evaluate(() => {
            const totals = [...document.querySelectorAll(".facet")].map(group =>
                [...group.querySelectorAll(".facet-val")]
                    .map(value => Number((value.getAttribute("title") ?? "0").replace(/,/g, "")))
                    .reduce((sum, count) => sum + count, 0),
            )

            return totals.length > 0 ? Math.max(...totals) : -1
        })

    const windowCount = async (page: import("@playwright/test").Page) => {
        const label = await page.locator(".timeline-label").innerText()
        const match = label.match(/([\d,]+) in window/)

        return match ? Number(match[1].replace(/,/g, "")) : -1
    }

    test("agree once a window is selected", async ({ page }) => {
        await openDemo(page)

        const chart = (await page.locator(".timeline").boundingBox())!
        const y = chart.y + chart.height * 0.45

        await page.mouse.move(chart.x + chart.width * 0.3, y)
        await page.mouse.down()
        await page.mouse.move(chart.x + chart.width * 0.6, y, { steps: 8 })
        await page.mouse.up()

        // the chart says "N in window" and the sidebar facets describe that same
        // window: the numbers must not disagree
        await expect.poll(async () => windowCount(page)).toBeGreaterThan(0)
        await expect.poll(async () => biggestFacetTotal(page)).toBe(await windowCount(page))
    })

    test("the view count around the window is at least the window", async ({ page }) => {
        await openDemo(page)

        const chart = (await page.locator(".timeline").boundingBox())!
        const y = chart.y + chart.height * 0.45

        await page.mouse.move(chart.x + chart.width * 0.3, y)
        await page.mouse.down()
        await page.mouse.move(chart.x + chart.width * 0.6, y, { steps: 8 })
        await page.mouse.up()

        const label = await page.locator(".timeline-label").innerText()
        const inWindow = Number((label.match(/([\d,]+) in window/) ?? ["", "0"])[1].replace(/,/g, ""))
        const inView = Number((label.match(/([\d,]+) in view/) ?? ["", "0"])[1].replace(/,/g, ""))

        expect(inView).toBeGreaterThan(inWindow)
    })
})

test.describe("scanning only the selected window", () => {
    test("the reads carry the selected window", async ({ page }) => {
        const reads: string[] = []
        page.on("request", request => {
            if (request.url().includes("/api/v1/records")) {
                reads.push(request.url())
            }
        })

        await page.goto("/")
        await waitForRows(page, 100)

        const chart = (await page.locator(".timeline").boundingBox())!
        const y = chart.y + chart.height * 0.45

        await page.mouse.move(chart.x + chart.width * 0.3, y)
        await page.mouse.down()
        await page.mouse.move(chart.x + chart.width * 0.6, y, { steps: 8 })
        await page.mouse.up()

        // a read that knows its window can scan the window instead of the buffer
        await expect.poll(() => reads.some(url => url.includes("from=") && url.includes("to="))).toBe(true)
    })
})
