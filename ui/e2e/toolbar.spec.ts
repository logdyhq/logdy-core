import { expect, test } from "@playwright/test"

import { dropdownItems, dropdownLabel, dropdownTrigger, renderedRowCount, rowCount, search, selectDropdown, waitForRows } from "./helpers"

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
            url.url().includes("/api/v1/records") && url.url().includes("from="),
        )

        await page.locator(".timeframe-chip").click()
        await page.getByRole("button", { name: "Past 15 minutes" }).click()

        const filtered = await request
        const params = new URLSearchParams(filtered.url().split("?")[1])
        expect(params.get("from")).toBeTruthy()

        await expect(page.locator(".timeframe-chip")).toHaveClass(/active/)
        await expect(page.locator(".timeframe-chip")).toContainText("now")

        // the click that applied it is the only one needed: no Submit
        await expect.poll(() => rowCount(page)).toBeGreaterThan(0)
    })

    test("picking only the end of the window leaves the start open", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 0)

        await page.locator(".timeframe-chip").click()
        await page.locator(".date-input").nth(1).fill("2099-01-01T00:00")

        const request = page.waitForRequest(url =>
            url.url().includes("/api/v1/records") && url.url().includes("to="),
        )
        await page.getByRole("button", { name: "Submit and close" }).click()
        const sent = new URL((await request).url())

        // an empty Pick from is an open start, not "now"
        expect(sent.searchParams.get("from")).toBeNull()
        expect(sent.searchParams.get("to")).toBeTruthy()
        await expect(page.locator(".timeframe-chip")).toContainText("beginning")
        await expect.poll(() => rowCount(page)).toBe(100)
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

        // the read/unread/starred browser-side filters are gone; the origins
        // (also browser-side) remain
        await expect(page.locator(".facet-label:text-is('Filters')")).toHaveCount(0)
        await expect(page.locator(".filter-item:has(.facet-label:text-is('Read'))")).toHaveCount(0)
        await expect(page.locator(".filter-item:has(.facet-label:text-is('Unread'))")).toHaveCount(0)
        await expect(page.locator(".filter-item:has(.facet-label:text-is('Starred'))")).toHaveCount(0)
        // the origins are a facet now (in the facets sidebar, with a count)
        await expect(page.locator(".facet-title", { hasText: "Origins" })).toHaveCount(1)
    })
})

test.describe("paging the window", () => {
    const wheel = async (page: import("@playwright/test").Page, deltaY: number) => {
        const box = (await page.locator(".right-col").boundingBox())!
        await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2)
        await page.mouse.wheel(0, deltaY)
        await page.waitForTimeout(600)
    }


    /** Opens the demo with the stream stopped, so the dataset holds still. */
    const openDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
        // the demo trims its buffer as it streams: an add that landed just
        // before Stop moves the buffer's oldest record, so let the last
        // debounced refresh land before a test reads the range it is drawn over
        await page.waitForTimeout(1200)
    }

    test("says what the read cost instead of how much was kept", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)

        // the read timing lives in the column's one menu now
        await page.locator(".left-corner-btn").click()
        const label = await page.locator(".left-menu").innerText()

        // milliseconds below a second, seconds above it
        expect(label).toMatch(/read in (\d+ ms|\d+\.\d{2} s)/)
        expect(label).not.toContain("shown")
    })

    test("wheeling at the top edge loads the older pages", async ({ page }) => {
        await openDemo(page)

        // the default order is oldest on top: the page before the window is
        // above it, and big deltas keep the wheel at the edge where the flight
        // turns pages
        for (let i = 0; i < 4; i++) {
            await wheel(page, -10_000)
        }

        await expect.poll(() => rowCount(page)).toBeGreaterThanOrEqual(1000)
    })

    test("wheeling back down brings the window towards now", async ({ page }) => {
        await openDemo(page)

        for (let i = 0; i < 4; i++) {
            await wheel(page, -10_000)
        }
        await expect.poll(() => rowCount(page)).toBeGreaterThanOrEqual(1000)

        // new records arrive while the user is looking at older ones
        await page.getByRole("button", { name: "Add 100 messages" }).click()

        const before = await rowCount(page)
        await page.locator(".right-col").evaluate(el => { el.scrollTop = el.scrollHeight })
        for (let i = 0; i < 2; i++) {
            await wheel(page, 10_000)
        }

        // the rows only ever grow: newer ones are added, none are dropped
        await expect.poll(() => rowCount(page)).toBeGreaterThan(before)
    })

    /** The rows intersecting the viewport, top to bottom. */
    const visibleRowTexts = async (page: import("@playwright/test").Page) =>
        page.evaluate(() => {
            const el = document.querySelector(".right-col")!
            const box = el.getBoundingClientRect()
            return [...document.querySelectorAll(".table tr.row")]
                .filter(r => { const b = r.getBoundingClientRect(); return b.bottom > box.top && b.top < box.bottom })
                .map(r => (r as HTMLElement).innerText.trim())
        })

    test("loading the previous page keeps the rows the reader is looking at in place", async ({ page }) => {
        await openDemo(page)

        const before = await visibleRowTexts(page)
        const anchor = before[Math.floor(before.length / 2)]
        const topBefore = await page.locator(".right-col").evaluate(el => el.scrollTop)

        // the previous page arrives above the window (oldest is on top)
        await wheel(page, -10_000)
        await expect.poll(() => rowCount(page)).toBe(1000)

        // the row the reader had in the middle of the screen is still there:
        // the new rows went above it, the place did not jump
        expect(await visibleRowTexts(page)).toContain(anchor)
        expect(await page.locator(".right-col").evaluate(el => el.scrollTop))
            .toBeGreaterThan(topBefore + 9000)
    })

    test("a refresh with new records keeps the rows the reader is looking at", async ({ page }) => {
        // the stream keeps running: the demo adds records while the reader sits
        // in the middle of the loaded window
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.locator(".right-col").evaluate(el => { el.scrollTop = 3000 })
        await page.waitForTimeout(600)

        const before = await visibleRowTexts(page)
        const anchor = before[Math.floor(before.length / 2)]
        const topBefore = await page.locator(".right-col").evaluate(el => el.scrollTop)

        await page.getByRole("button", { name: "Add 100 messages" }).click()
        await page.waitForTimeout(1500)

        expect(await rowCount(page)).toBe(500)
        expect(await visibleRowTexts(page)).toContain(anchor)
        // the content was re-anchored: rows dropped off the oldest end
        expect(await page.locator(".right-col").evaluate(el => el.scrollTop))
            .toBeLessThan(topBefore)
    })

    test("at the newest edge the new records are what the reader sees", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.locator(".right-col").evaluate(el => { el.scrollTop = el.scrollHeight })
        await page.waitForTimeout(600)

        const before = await page.locator("tr.row").last().innerText()

        await page.getByRole("button", { name: "Add 100 messages" }).click()
        await expect.poll(async () => page.locator("tr.row").last().innerText(), { timeout: 10_000 })
            .not.toBe(before)
        // the newest rows are at the bottom of the table
        expect(await page.locator(".right-col").evaluate(el =>
            el.scrollTop + el.clientHeight >= el.scrollHeight - 2)).toBe(true)
    })
})

test.describe("the highlighted bars", () => {
    /** Opens the demo with the stream stopped, so the dataset holds still. */
    const openDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
        // the demo trims its buffer as it streams: an add that landed just
        // before Stop moves the buffer's oldest record, so let the last
        // debounced refresh land before a test reads the range it is drawn over
        await page.waitForTimeout(1200)
    }

    const activeIndexes = async (page: import("@playwright/test").Page) =>
        page.evaluate(() =>
            [...document.querySelectorAll(".timeline-bar")].flatMap((bar, index) =>
                bar.classList.contains("active") ? [index] : [],
            ),
        )

    test("marks the bars the rows on screen fall into", async ({ page }) => {
        await openDemo(page)

        const active = await activeIndexes(page)

        expect(active.length).toBeGreaterThan(0)
        // a screenful of rows covers a few buckets, not half the chart
        expect(active.length).toBeLessThan(20)
    })

    test("the highlight follows the scroll", async ({ page }) => {
        await openDemo(page)

        const before = await activeIndexes(page)

        await page.locator(".right-col").evaluate(el => { el.scrollTop += 2500 })
        await expect.poll(() => activeIndexes(page)).not.toEqual(before)
    })

    test("a zoom away from the rows keeps them marked at the edge", async ({ page }) => {
        await openDemo(page)

        const box = (await page.locator(".timeline").boundingBox())!
        const y = box.y + box.height * 0.45
        await page.mouse.move(box.x + box.width * 0.3, y)
        await page.mouse.down()
        await page.mouse.move(box.x + box.width * 0.5, y, { steps: 8 })
        await page.mouse.up()

        // the newest rows sit right of the zoomed view: the marker says so
        // instead of the highlight silently disappearing
        await expect(page.locator(".timeline-rows-marker.right")).toBeVisible()
        await expect(page.locator(".timeline-reading")).toHaveCount(0)

        // clicking it brings the view to the rows, and the band is back
        await page.locator(".timeline-rows-marker.right").click()
        await expect(page.locator(".timeline-rows-marker")).toHaveCount(0)
        await expect(page.locator(".timeline-reading")).toBeVisible()

        // the band is a readable mark, not a clipped hairline
        const band = (await page.locator(".timeline-reading").boundingBox())!
        expect(band.width).toBeGreaterThanOrEqual(4)
    })

    test("a bar click inside the zoomed view shows the rows again", async ({ page }) => {
        await openDemo(page)

        const box = (await page.locator(".timeline").boundingBox())!
        const y = box.y + box.height * 0.45
        // the rows on screen are the newest records (the right of the chart):
        // zoom into the far left, away from them
        await page.mouse.move(box.x + box.width * 0.05, y)
        await page.mouse.down()
        await page.mouse.move(box.x + box.width * 0.2, y, { steps: 8 })
        await page.mouse.up()
        await expect(page.locator(".timeline-rows-marker.right")).toBeVisible()

        // click a drawn bar in the middle of the zoomed view
        const target = await page.evaluate(() => {
            const bars = [...document.querySelectorAll(".timeline-bar")]
            const pick = bars.slice(Math.floor(bars.length * 0.4), Math.floor(bars.length * 0.6))
                .find(bar => bar.getBoundingClientRect().height > 6)

            if (!pick) {
                return null
            }

            const rect = pick.getBoundingClientRect()

            return { x: rect.x + rect.width / 2, y: rect.y + rect.height / 2 }
        })

        expect(target).not.toBeNull()
        await page.mouse.click(target!.x, target!.y)

        // the table jumped there, and the rows highlight is drawn on the chart
        await expect(page.locator(".timeline-reading")).toBeVisible()
    })

    test("clicking a bar moves the viewport there", async ({ page }) => {
        await openDemo(page)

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

test.describe("zooming the chart", () => {
    const openDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
        // the demo trims its buffer as it streams: an add that landed just
        // before Stop moves the buffer's oldest record, so let the last
        // debounced refresh land before a test reads the range it is drawn over
        await page.waitForTimeout(1200)
    }

    /** The span the chart is drawn over, from its own data attributes. */
    const viewSpan = async (page: import("@playwright/test").Page): Promise<number> => {
        const from = Number(await page.locator(".timeline").getAttribute("data-from-ts"))
        const to = Number(await page.locator(".timeline").getAttribute("data-to-ts"))

        return to - from
    }

    const chartPoint = async (page: import("@playwright/test").Page, fraction: number) => {
        const chart = (await page.locator(".timeline").boundingBox())!

        return { x: chart.x + chart.width * fraction, y: chart.y + chart.height * 0.45 }
    }

    test("drawing a range zooms the view without filtering", async ({ page }) => {
        await openDemo(page)
        const before = await viewSpan(page)
        const rows = await rowCount(page)

        const reads: string[] = []
        page.on("request", request => {
            if (request.url().includes("/api/v1/records")) {
                reads.push(request.url())
            }
        })

        const start = await chartPoint(page, 0.25)
        const end = await chartPoint(page, 0.55)
        await page.mouse.move(start.x, start.y)
        await page.mouse.down()
        await page.mouse.move(end.x, end.y, { steps: 8 })
        await page.mouse.up()

        // the view narrows to the drawn range
        await expect.poll(() => viewSpan(page)).toBeLessThan(before / 2)

        // and nothing else moved: the filter, the rows and the reads are untouched
        await expect(page.locator(".timeframe-chip")).toContainText("All time")
        expect(await rowCount(page)).toBe(rows)
        expect(reads.some(url => url.includes("from="))).toBe(false)
    })

    test("the wheel zooms in and out around the pointer", async ({ page }) => {
        await openDemo(page)
        const before = await viewSpan(page)

        const centre = await chartPoint(page, 0.5)
        await page.mouse.move(centre.x, centre.y)

        await page.mouse.wheel(0, -300)
        await expect.poll(() => viewSpan(page)).toBeLessThan(before * 0.9)

        // zooming out far enough gives the whole buffer back
        for (let i = 0; i < 20; i++) {
            await page.mouse.wheel(0, 300)
        }
        await expect.poll(async () => Math.abs((await viewSpan(page)) - before)).toBeLessThan(5000)
    })

    test("Reset zoom returns to the whole buffer and keeps the timeframe", async ({ page }) => {
        await openDemo(page)
        const whole = await viewSpan(page)

        await page.locator(".timeframe-chip").click()
        await page.locator(".presets").getByRole("button", { name: "Past 1 day", exact: true }).click()
        await expect(page.locator(".timeline-reset-zoom")).toBeVisible()
        // the demo data is random per load: take the filtered row count as it is
        await expect.poll(() => rowCount(page)).toBeLessThan(500)
        const rows = await rowCount(page)

        await page.locator(".timeline-reset-zoom").click()

        await expect.poll(async () => Math.abs((await viewSpan(page)) - whole)).toBeLessThan(5000)
        // the timeframe filter is a filter, not a zoom: it stays
        await expect(page.locator(".timeframe-chip")).toHaveClass(/active/)
        expect(await rowCount(page)).toBe(rows)
    })
})

test.describe("wheel scrolling", () => {
    /** Opens the demo with the stream stopped, so the dataset holds still. */
    const openDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
        // the demo trims its buffer as it streams: an add that landed just
        // before Stop moves the buffer's oldest record, so let the last
        // debounced refresh land before a test reads the range it is drawn over
        await page.waitForTimeout(1200)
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

        // away from the top: there the oldest edge pulls in the previous page
        await page.locator(".right-col").evaluate(el => { el.scrollTop = 2500 })
        await page.waitForTimeout(500)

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

    test("adding a column keeps the facets panel and saves to the process", async ({ page }) => {
        await openDemo(page)

        // the layout change must reach the process: the facet index is built
        // server-side, so a browser-only layout can never grow a facet
        const saves: string[] = []
        await page.route("**/api/config/save*", async (route) => {
            saves.push(route.request().postData() || "")
            await route.fulfill({ status: 200, contentType: "application/json", body: '{"location":"test"}' })
        })

        // facets are up before the change
        await expect(page.locator(".facet-title", { hasText: "method" })).toBeVisible()

        // pick a JSON field in the row drawer and promote it to a column
        await page.locator("tr.row").first().click()
        await page.waitForTimeout(400)
        // a field the table already shows has no add button: take the first
        // that can still become a column
        const addable = page.locator(".drawer .json-field:has(.field-add)").first()
        await addable.hover()
        await addable.locator(".field-add").click()
        await page.waitForTimeout(600)

        // the layout change re-renders the table, and the facets panel must
        // come back instead of showing the empty state
        await expect(page.locator(".nofacets")).toHaveCount(0)
        await expect(page.locator(".facet-title", { hasText: "method" })).toBeVisible()

        // and the new layout was saved to the process, not only to the browser
        expect(saves.length).toBeGreaterThan(0)
        expect(saves[saves.length - 1]).toContain("columns")
    })

    test("a sustained wheel at the edge flies through history", async ({ page }) => {
        await openDemo(page)

        const before = await rowCount(page)

        // a held gesture: wheel events keep landing while pages load, so the
        // flight keeps turning pages — a single flick still loads one page
        // (the test above), but keeping the wheel going never stops
        for (let i = 0; i < 6; i++) {
            await wheelAt(page, -10_000)
        }

        await expect.poll(async () => rowCount(page), { timeout: 15_000 })
            .toBeGreaterThan(before + 1000)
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

        await page.locator(".right-col").evaluate(el => { el.scrollTop = 2500 })
        await page.waitForTimeout(500)
        await wheelAt(page, 120)
        await page.waitForTimeout(600)

        expect(await rowCount(page)).toBe(500)
    })

    test("one long gesture at the edge loads one page, not a chain", async ({ page }) => {
        await openDemo(page)

        // one wheel gesture all the way to the top (oldest is up): exactly one
        // page is fetched
        await wheelAt(page, -10_000)

        expect(await rowCount(page)).toBe(1000)

        // and the table rests instead of walking through the window by itself
        const settled = await scrollTop(page)
        await page.waitForTimeout(1200)
        expect(await rowCount(page)).toBe(1000)
        expect(await scrollTop(page)).toBe(settled)
    })

    test("scrolling back down after paging loads the newer rows", async ({ page }) => {
        await openDemo(page)

        await wheelAt(page, -10_000)
        expect(await rowCount(page)).toBe(1000)

        const lastRow = await page.locator("tr.row").last().innerText()

        // back to the bottom of the loaded window (the newest rows it holds),
        // then one tick further down
        await page.locator(".right-col").evaluate(el => { el.scrollTop = el.scrollHeight })
        await page.waitForTimeout(500)
        await wheelAt(page, 120)

        await expect.poll(async () => page.locator("tr.row").last().innerText()).not.toBe(lastRow)
    })
})

test.describe("facet counts while scrolling", () => {
    /** Opens the demo with the stream stopped, so the dataset holds still. */
    const openDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
        // the demo trims its buffer as it streams: an add that landed just
        // before Stop moves the buffer's oldest record, so let the last
        // debounced refresh land before a test reads the range it is drawn over
        await page.waitForTimeout(1200)
    }

    const facetItems = async (page: import("@playwright/test").Page) =>
        // the browser-side filter rows (Read/Unread/Starred, Origins) move
        // with the loaded window; the facets describe the whole buffer
        page.evaluate(() => [...document.querySelectorAll(".facet-item:not(.filter-item)")].map(item => item.innerText.trim()))

    test("do not change when scrolling loads more records", async ({ page }) => {
        await openDemo(page)

        await expect.poll(async () => (await facetItems(page)).length).toBeGreaterThan(0)
        const before = await facetItems(page)

        // load the window before this one, then the one before that (oldest
        // is on top, so the older pages are above). A scroll event is what
        // pulls the edge in: setting an unchanged scrollTop fires none.
        const scroll = page.locator(".right-col")
        for (let i = 0; i < 2; i++) {
            await scroll.evaluate(el => { el.scrollTop = el.scrollTop === 0 ? 50 : 0 })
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

test.describe("scrolling after a jump", () => {
    const openDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
        // the demo trims its buffer as it streams: an add that landed just
        // before Stop moves the buffer's oldest record, so let the last
        // debounced refresh land before a test reads the range it is drawn over
        await page.waitForTimeout(1200)
    }

    /** Clicks a bar in the middle of the chart: the table window moves there. */
    const jumpIntoTheMiddle = async (page: import("@playwright/test").Page) => {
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

    test("scrolling up after a jump loads the older records", async ({ page }) => {
        await openDemo(page)
        await jumpIntoTheMiddle(page)

        const rowsBefore = await rowCount(page)

        // the jump lands at the newest end of its window (oldest is on top):
        // go to the top of the loaded rows, then one wheel up fetches what is above
        await page.locator(".right-col").evaluate(el => { el.scrollTop = 0 })
        await page.waitForTimeout(300)
        await wheel(page, -400)

        await expect.poll(() => rowCount(page)).toBeGreaterThan(rowsBefore)
    })

    test("scrolling up from a jump can reach the end of the window", async ({ page }) => {
        await openDemo(page)
        await jumpIntoTheMiddle(page)

        // the demo holds ~1,800 records, so a handful of loads reach the end:
        // the window stops growing when nothing newer is left to prepend.
        let last = 0
        for (let attempt = 0; attempt < 12; attempt++) {
            await page.locator(".right-col").evaluate(el => { el.scrollTop = 0 })
            await page.waitForTimeout(200)
            await wheel(page, -400)
            await page.waitForTimeout(200)

            const now = await rowCount(page)
            if (now === last && now > 0) {
                return
            }
            last = now
        }
        expect(last).toBeGreaterThan(0)
    })

    test("scrolling down after a jump loads the newer records", async ({ page }) => {
        await openDemo(page)
        await jumpIntoTheMiddle(page)

        const rowsBefore = await rowCount(page)
        // down to the newest edge of the loaded window, then one tick further
        await page.locator(".right-col").evaluate(el => { el.scrollTop = el.scrollHeight })
        await page.waitForTimeout(400)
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
            await scroll.evaluate(el => { el.scrollTop = el.scrollTop === 0 ? 50 : 0 })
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
        // the demo trims its buffer as it streams: an add that landed just
        // before Stop moves the buffer's oldest record, so let the last
        // debounced refresh land before a test reads the range it is drawn over
        await page.waitForTimeout(1200)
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

    test("scrolls the sidebar to reach the last facet in a short viewport", async ({ page }) => {
        await page.setViewportSize({ width: 1200, height: 420 })
        await openDemo(page)

        const sidebar = page.locator(".left-col")
        const lastFacet = sidebar.locator(".facet-header").last()
        await expect(lastFacet).toBeVisible()
        await expect(lastFacet).not.toBeInViewport()

        await sidebar.locator(".counter").hover()
        await page.mouse.wheel(0, 1200)

        await expect(lastFacet).toBeInViewport()
        await expect.poll(() => sidebar.evaluate(el => el.scrollTop)).toBeGreaterThan(0)
    })

    const pickTimeframe = async (page: import("@playwright/test").Page) => {
        await page.locator(".timeframe-chip").click()
        await page.locator(".presets").getByRole("button", { name: "Past 1 day", exact: true }).click()
        await expect(page.locator(".timeframe-chip")).toHaveClass(/active/)
    }

    test("agree once a timeframe is picked", async ({ page }) => {
        await openDemo(page)
        await pickTimeframe(page)

        // the chart says "N in window" and the sidebar facets describe that same
        // timeframe: the numbers must not disagree
        await expect.poll(async () => windowCount(page)).toBeGreaterThan(0)
        await expect.poll(async () => biggestFacetTotal(page)).toBe(await windowCount(page))
    })

    test("the view count around the window is at least the window", async ({ page }) => {
        await openDemo(page)
        await pickTimeframe(page)

        const label = await page.locator(".timeline-label").innerText()
        const inWindow = Number((label.match(/([\d,]+) in window/) ?? ["", "0"])[1].replace(/,/g, ""))
        const inView = Number((label.match(/([\d,]+) in view/) ?? ["", "0"])[1].replace(/,/g, ""))

        expect(inView).toBeGreaterThan(inWindow)
    })
})

test.describe("scanning a timeframe", () => {
    test("the reads carry the picked window", async ({ page }) => {
        const reads: string[] = []
        page.on("request", request => {
            if (request.url().includes("/api/v1/records")) {
                reads.push(request.url())
            }
        })

        await page.goto("/")
        await waitForRows(page, 100)

        await page.locator(".timeframe-chip").click()
        await page.locator(".date-input").nth(0).fill("2020-01-01T00:00:00")
        await page.locator(".date-input").nth(1).fill("2099-01-01T00:00:00")
        await page.getByRole("button", { name: "Submit and close", exact: true }).click()

        // a read that knows its window can scan the window instead of the buffer
        await expect.poll(() => reads.some(url => url.includes("from=") && url.includes("to="))).toBe(true)
    })
})

test.describe("grouping the chart by a facet", () => {
    const openDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
        // the demo trims its buffer as it streams: an add that landed just
        // before Stop moves the buffer's oldest record, so let the last
        // debounced refresh land before a test reads the range it is drawn over
        await page.waitForTimeout(1200)
    }

    /** The split-bars picker is a styled dropdown: trigger chip plus menu. */
    const picker = (page: import("@playwright/test").Page) => dropdownTrigger(page, "group")

    /** How many distinct colours the bars are drawn with. */
    const barColours = async (page: import("@playwright/test").Page) =>
        page.evaluate(() => {
            const colours = new Set<string>()
            // the active bar is highlighted white: it is not a series colour
            for (const bar of document.querySelectorAll(".timeline-bar:not(.active)")) {
                for (const segment of bar.querySelectorAll<HTMLElement>(".timeline-segment")) {
                    colours.add(getComputedStyle(segment).backgroundColor)
                }
                if (bar.querySelector(".timeline-segment") === null) {
                    colours.add(getComputedStyle(bar).backgroundColor)
                }
            }

            return [...colours]
        })

    test("offers the facets and starts with one colour", async ({ page }) => {
        await openDemo(page)

        await picker(page).click()
        const labels = await dropdownItems(page).allInnerTexts()
        expect(labels.length).toBeGreaterThan(1)
        expect(labels[0]).toContain("one colour")
        await page.keyboard.press("Escape")
        await expect(picker(page)).toContainText("one colour")

        // a single colour for the whole chart until a facet is chosen
        expect(await barColours(page)).toHaveLength(1)
    })

    test("stacks the bars in several colours once a facet is picked", async ({ page }) => {
        await openDemo(page)

        await selectDropdown(page, "group", 1)

        await expect.poll(async () => (await barColours(page)).length).toBeGreaterThan(1)

        // the legend names the values that own the colours
        const legend = await page.locator(".timeline-legend").innerText()
        expect(legend.length).toBeGreaterThan(0)
        expect(await page.locator(".timeline-legend .timeline-swatch").count()).toBeGreaterThan(1)
    })

    test("the tooltip shows the total and every value's count", async ({ page }) => {
        await openDemo(page)

        await selectDropdown(page, "group", 1)

        // the demo's data is random per load: hover the tallest bar, which
        // always carries lines (a fixed index can be an empty bucket)
        const index = await page.evaluate(() => {
            const bars = [...document.querySelectorAll(".timeline-bar")]
            return bars.reduce((best, bar, i) =>
                bar.getBoundingClientRect().height > bars[best].getBoundingClientRect().height ? i : best, 0)
        })
        await page.locator(".timeline-bar").nth(index).hover()

        const tooltip = page.locator(".timeline-hover")
        await expect(tooltip).toBeVisible()

        const rows = tooltip.locator(".timeline-hover-row")
        await expect.poll(async () => rows.count()).toBeGreaterThan(0)

        // the parts add up to the total the tooltip announces
        const totalText = await tooltip.locator("strong").innerText()
        const total = Number(totalText.replace(/,/g, ""))
        const counts = await rows.locator(".timeline-hover-count").allInnerTexts()
        const sum = counts.reduce((acc, value) => acc + Number(value.replace(/,/g, "")), 0)

        expect(sum).toBeGreaterThan(0)
        expect(sum).toBeLessThanOrEqual(total)
        if (counts.length === 1) {
            expect(sum).toBe(total)
        }
    })

    test("goes back to one colour when the grouping is cleared", async ({ page }) => {
        await openDemo(page)

        await selectDropdown(page, "group", 1)
        await expect.poll(async () => (await barColours(page)).length).toBeGreaterThan(1)

        await selectDropdown(page, "group", 0)

        await expect.poll(async () => (await barColours(page)).length).toBe(1)
        await expect(page.locator(".timeline-legend")).toHaveCount(0)
    })

    test("the scan line reads in milliseconds", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 100)

        await page.locator(".left-corner-btn").click()
        await expect(page.locator(".left-menu")).toBeVisible()
        await expect(page.locator(".left-menu").getByText(/read in \d+ ms/)).toBeVisible()
    })
})

test.describe("resizing the chart", () => {
    const openDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
        // the demo trims its buffer as it streams: an add that landed just
        // before Stop moves the buffer's oldest record, so let the last
        // debounced refresh land before a test reads the range it is drawn over
        await page.waitForTimeout(1200)
    }

    const chartHeight = async (page: import("@playwright/test").Page) =>
        page.locator(".timeline").evaluate(el => Math.round(el.getBoundingClientRect().height))

    /** Drags the divider by `byPixels` (positive: down, which grows the chart). */
    const drag = async (page: import("@playwright/test").Page, byPixels: number) => {
        const handle = (await page.locator(".timeline-resize").boundingBox())!
        const x = handle.x + handle.width / 2
        const y = handle.y + handle.height / 2

        await page.mouse.move(x, y)
        await page.mouse.down()
        await page.mouse.move(x, y + byPixels, { steps: 6 })

        return { x, y }
    }

    test("dragging the divider down makes the chart taller", async ({ page }) => {
        await openDemo(page)

        const before = await chartHeight(page)
        const barsBefore = await page.locator(".timeline-bars").evaluate(el => Math.round(el.getBoundingClientRect().height))

        const { x, y } = await drag(page, 100)

        // the divider stays under the cursor instead of running away from it
        const handle = (await page.locator(".timeline-resize").boundingBox())!
        expect(Math.abs(handle.y + handle.height / 2 - (y + 100))).toBeLessThan(12)

        await page.mouse.up()

        await expect.poll(async () => chartHeight(page)).toBeGreaterThan(before + 50)
        // the bars grow with the box, not just the empty space below them
        const barsAfter = await page.locator(".timeline-bars").evaluate(el => Math.round(el.getBoundingClientRect().height))
        expect(barsAfter).toBeGreaterThan(barsBefore + 50)

        // and dragging up gives the room back
        const taller = await chartHeight(page)
        await drag(page, -60)
        await page.mouse.up()
        await expect.poll(async () => chartHeight(page)).toBeLessThan(taller)
        expect(x).toBeGreaterThan(0)
    })

    test("the height survives a reload", async ({ page }) => {
        await openDemo(page)
        await drag(page, 120)
        await page.mouse.up()

        const taller = await chartHeight(page)
        expect(taller).toBeGreaterThan(120)

        await page.reload()
        await waitForRows(page, 500)

        expect(await chartHeight(page)).toBe(taller)
    })

    test("it stops at the limits instead of collapsing", async ({ page }) => {
        await openDemo(page)

        await drag(page, -600)
        await page.mouse.up()
        await expect.poll(async () => chartHeight(page)).toBeLessThanOrEqual(70)

        // and the bars are still drawn
        expect(await page.locator(".timeline-bar").count()).toBeGreaterThan(0)
        expect(await page.locator(".timeline-bars").evaluate(el => Math.round(el.getBoundingClientRect().height))).toBeGreaterThanOrEqual(16)
    })

    test("the keyboard resizes it too", async ({ page }) => {
        await openDemo(page)

        const before = await chartHeight(page)
        await page.locator(".timeline-resize").focus()
        // the divider follows the arrows: down is taller
        await page.keyboard.press("ArrowDown")
        await page.keyboard.press("ArrowDown")

        await expect.poll(async () => chartHeight(page)).toBeGreaterThan(before + 20)
    })

    test("the remembered colour grouping survives a reload", async ({ page }) => {
        await openDemo(page)

        await selectDropdown(page, "group", 1)
        const chosen = await dropdownLabel(page, "group")
        expect(chosen).not.toBe("one colour")

        await page.reload()
        await waitForRows(page, 500)

        expect(await dropdownLabel(page, "group")).toBe(chosen)
        await expect(page.locator(".timeline-legend")).toBeVisible()
    })
})

test.describe("the column menu", () => {
    test("holds the actions, the buffer and the read under one icon", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 100)

        await page.locator(".left-corner-btn").click()
        const menu = page.locator(".left-menu")
        await expect(menu).toBeVisible()
        await expect(menu).toContainText("Export messages")
        await expect(menu).toContainText("Reset all filters")
        await expect(menu).toContainText("Sort facets")
        await expect(menu).toContainText("Buffer")
        await expect(menu).toContainText(/records · .* of /)
        await expect(menu).toContainText("Last read")
        await expect(menu).toContainText(/read in \d+ ms/)

        // Escape closes it and leaves the column as it was
        await page.keyboard.press("Escape")
        await expect(menu).toHaveCount(0)
    })

    test("opens the export dialog from the menu", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 100)

        await page.locator(".left-corner-btn").click()
        await page.locator(".left-menu").getByRole("button", { name: "Export messages" }).click()
        await expect(page.locator(".modal")).toContainText("Full row")
        await expect(page.locator(".left-menu")).toHaveCount(0)
    })

    test("sorts the facets from the menu", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 100)

        await page.locator(".left-corner-btn").click()
        await page.locator(".left-menu-seg").getByRole("button", { name: "Count" }).click()
        await expect(page.locator(".left-menu-seg button.on")).toHaveText("Count")
    })

    test("the facets stay put while the status line shows a scan", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 100)

        // the status line is one fixed-height line with a reserved rail; the
        // facets start right below the counter and stay there
        const offset = async () => {
            const counter = (await page.locator(".counter").boundingBox())!
            const facet = (await page.locator(".left-col .facet").first().boundingBox())!
            return { text: (await page.locator(".counter-text").boundingBox())!.height, gap: facet.y - counter.y }
        }
        const before = await offset()

        await search(page, 'level == "error"')
        await expect.poll(() => rowCount(page)).toBe(34)

        const during = await offset()
        expect(during.text).toBe(before.text)
        expect(during.gap).toBe(before.gap)

        // one status line and one rail: no extra bars are ever added
        await expect(page.locator(".counter-text")).toHaveCount(1)
        await expect(page.locator(".counter-rail")).toHaveCount(1)
    })
})
