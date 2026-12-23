import { expect, test } from "@playwright/test"

import { RECORDS } from "./fixture"
import { dropdownTrigger, search, selectDropdown, waitForRows } from "./helpers"

test.describe("log timeline", () => {
    test.beforeEach(async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 0)
    })

    test("charts the whole buffer, not just the page", async ({ page }) => {
        const chart = page.locator(".timeline")
        await expect(chart).toBeVisible()

        // the page holds 200 rows; the chart counts all 100 fixture records
        await expect(chart).toContainText(`${RECORDS} matching`)

        // the bar count follows the chart width now; see the "bar count" block
        const bars = page.locator(".timeline-bar")
        expect(await bars.count()).toBeGreaterThan(60)
    })

    test("follows the query", async ({ page }) => {
        await search(page, 'level == "error"')

        // the fixture has 34 error records
        await expect(page.locator(".timeline")).toContainText("34 matching")
    })

    test("the timeframe tint disappears when the timeframe is cleared", async ({ page }) => {
        await page.locator(".timeframe-chip").click()
        await page.locator(".presets").getByRole("button", { name: "Past 1 day", exact: true }).click()

        await expect(page.locator(".timeline-filter")).toHaveCount(1)

        await page.locator(".timeframe-clear").click()

        await expect(page.locator(".timeline-filter")).toHaveCount(0)
        await expect(page.locator(".timeframe-chip")).toContainText("All time")
    })
})

test.describe("bar count", () => {
    test("follows the width of the chart by default", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 0)

        const width = (await page.locator(".timeline").boundingBox())!.width
        const bars = await page.locator(".timeline-bar").count()

        // ~8px per bar, so a wide window shows more detail than the old fixed 60
        expect(bars).toBeGreaterThan(60)
        expect(Math.abs(bars - Math.round(width / 8))).toBeLessThanOrEqual(2)
        await expect(dropdownTrigger(page, "buckets")).toContainText("auto bars")
    })

    test("can be pinned and the choice survives a reload", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 0)

        const request = page.waitForRequest(url => {
            if (!url.url().includes("/api/v1/histogram")) {
                return false
            }

            return new URLSearchParams(url.url().split("?")[1]).get("buckets") === "120"
        })

        await selectDropdown(page, "buckets", 3)
        await request
        await expect(page.locator(".timeline-bar")).toHaveCount(120)

        await page.reload()
        await waitForRows(page, 0)

        await expect(dropdownTrigger(page, "buckets")).toContainText("120 bars")
        await expect(page.locator(".timeline-bar")).toHaveCount(120)
    })

    test("auto restores the width driven count", async ({ page }) => {
        await page.goto("/")
        await waitForRows(page, 0)

        await selectDropdown(page, "buckets", 1)
        await expect(page.locator(".timeline-bar")).toHaveCount(30)

        await selectDropdown(page, "buckets", 0)

        // the histogram reloads after the choice; the bars follow it
        await expect.poll(async () => page.locator(".timeline-bar").count()).toBeGreaterThan(30)
    })
})

test.describe("zooming deeper", () => {
    const dragOn = async (page: import("@playwright/test").Page, from: number, to: number) => {
        const chart = (await page.locator(".timeline").boundingBox())!
        const y = chart.y + chart.height / 2

        await page.mouse.move(chart.x + chart.width * from, y)
        await page.mouse.down()
        await page.mouse.move(chart.x + chart.width * to, y, { steps: 8 })
        await page.mouse.up()
    }

    test("dragging inside the zoomed view zooms deeper", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()

        const whole = await chartRange(page)
        await dragOn(page, 0.2, 0.5)
        await expect.poll(async () => {
            const now = await chartRange(page)

            return (now.to - now.from) / (whole.to - whole.from)
        }).toBeLessThan(0.9)
        const first = await chartRange(page)

        // a drag over the zoomed view is a new, narrower view
        await dragOn(page, 0.3, 0.6)
        await expect.poll(async () => {
            const now = await chartRange(page)

            return now.to - now.from
        }).toBeLessThan(first.to - first.from)

        await expect(page.locator(".timeline-label")).toContainText("zoomed")
    })

    test("hovering a bar shows the count and its time range", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 0)

        const bar = await page.evaluate(() => {
            const bars = [...document.querySelectorAll(".timeline-bar")]
            const target = bars.reduce((tallest, bar) => {
                const box = bar.getBoundingClientRect()
                return box.height > tallest.height ? { box, height: box.height } : tallest
            }, { box: null as DOMRect | null, height: 0 })

            if (!target.box) {
                return null
            }

            return { x: target.box.x + target.box.width / 2, y: target.box.y + target.box.height / 2 }
        })

        expect(bar).not.toBeNull()
        await page.mouse.move(bar!.x, bar!.y)

        const tooltip = page.locator(".timeline-hover")
        await expect(tooltip).toBeVisible()
        await expect(tooltip).toContainText(/line/)
        await expect(tooltip).toContainText(/–/)

        // the tip hangs beside the bar: the pointer is not under it
        const tip = (await tooltip.boundingBox())!
        expect(bar!.x < tip.x || bar!.x > tip.x + tip.width).toBe(true)
    })

    test("the tooltip flips to the left near the right edge of the chart", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()

        const target = await page.evaluate(() => {
            const bars = [...document.querySelectorAll(".timeline-bar")]
            const pick = bars.slice(Math.floor(bars.length * 0.9))
                .find(bar => bar.getBoundingClientRect().height > 6)

            if (!pick) {
                return null
            }

            const box = pick.getBoundingClientRect()

            return { x: box.x + box.width / 2, y: box.y + box.height / 2 }
        })

        expect(target).not.toBeNull()
        await page.mouse.move(target!.x, target!.y)

        const tooltip = page.locator(".timeline-hover")
        await expect(tooltip).toBeVisible()
        await expect(tooltip).toHaveClass(/\bleft\b/)

        // the tip stays inside the chart and to the left of the pointer
        const chart = (await page.locator(".timeline").boundingBox())!
        const tip = (await tooltip.boundingBox())!
        expect(tip.x).toBeGreaterThanOrEqual(chart.x - 1)
        expect(tip.x + tip.width).toBeLessThanOrEqual(chart.x + chart.width + 1)
        expect(tip.x + tip.width).toBeLessThan(target!.x)
    })
})

test.describe("sample dataset", () => {
    test("the demo spans two months with peaks", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 0)

        // two months of seeded traffic: about 1,800 records, not a handful
        const label = await page.locator(".timeline-label").innerText()
        const matched = Number(label.replace(/[^0-9]/g, "").slice(0, 5))

        expect(matched).toBeGreaterThan(1000)
        expect(await page.locator(".timeline-bar").count()).toBeGreaterThan(60)

        // and the buckets are hours wide, so a tooltip names a day
        const bar = await page.evaluate(() => {
            const bars = [...document.querySelectorAll(".timeline-bar")]
            const target = bars.reduce((tallest, bar) => {
                const box = bar.getBoundingClientRect()
                return box.height > tallest.height ? { box, height: box.height } : tallest
            }, { box: null as DOMRect | null, height: 0 })

            return target.box ? { x: target.box.x + target.box.width / 2, y: target.box.y + target.box.height / 2 } : null
        })

        await page.mouse.move(bar!.x, bar!.y)
        await expect(page.locator(".timeline-hover")).toContainText(/\d{1,2}:\d{2}/)
    })
})

test.describe("drag affordances", () => {
    const cursorAt = async (page: import("@playwright/test").Page, x: number, y: number) => {
        await page.mouse.move(x, y)

        return page.evaluate(([px, py]) => {
            const element = document.elementFromPoint(px, py)

            return element ? getComputedStyle(element).cursor : ""
        }, [x, y])
    }

    test("the chart offers a crosshair for drag-zoom", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 0)

        const box = (await page.locator(".timeline").boundingBox())!

        expect(await cursorAt(page, box.x + box.width * 0.5, box.y + box.height * 0.45)).toBe("crosshair")
    })

    test("shows the dates of both edges while dragging", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 0)

        const box = (await page.locator(".timeline").boundingBox())!
        const y = box.y + box.height * 0.45

        await page.mouse.move(box.x + box.width * 0.32, y)
        await page.mouse.down()
        await page.mouse.move(box.x + box.width * 0.5, y, { steps: 6 })

        const labels = page.locator(".timeline-edge-label")
        await expect(labels).toHaveCount(2)
        await expect(labels.first()).toHaveText(/\d{1,2}:\d{2}/)
        await expect(labels.last()).toHaveText(/\d{1,2}:\d{2}/)

        await page.mouse.up()

        // and they go away once the drag ends
        await expect(page.locator(".timeline-edge-label")).toHaveCount(0)
    })
})

const chartRange = async (page: import("@playwright/test").Page) => {
    const chart = page.locator(".timeline")

    return {
        from: Number(await chart.getAttribute("data-from-ts")),
        to: Number(await chart.getAttribute("data-to-ts")),
    }
}

test.describe("zooming by dragging", () => {
    /** The demo with the stream stopped: the buffer holds still, so the view
     *  range is a number a test can compare. */
    const openStillDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
        // the demo trims its buffer as it streams: let the last debounced
        // histogram land before a test reads the range it is drawn over
        await page.waitForTimeout(800)
    }

    const dragOn = async (page: import("@playwright/test").Page, from: number, to: number) => {
        const chart = (await page.locator(".timeline").boundingBox())!
        // on the bars, clear of the minimap strip above the axis
        const y = chart.y + chart.height * 0.4

        await page.mouse.move(chart.x + chart.width * from, y)
        await page.mouse.down()
        await page.mouse.move(chart.x + chart.width * to, y, { steps: 8 })
        await page.mouse.up()
    }

    /** Waits for the chart's histogram to land on a view narrower than `before`. */
    const waitForZoom = async (page: import("@playwright/test").Page, before: { from: number, to: number }) =>
        expect.poll(async () => {
            const now = await chartRange(page)

            return (now.to - now.from) / (before.to - before.from)
        }).toBeLessThan(0.9)

    test("dragging zooms the view and does not filter", async ({ page }) => {
        await openStillDemo(page)
        const before = await chartRange(page)
        const rows = await page.locator("table.table").first().getAttribute("data-rows")

        const reads: string[] = []
        page.on("request", request => {
            if (request.url().includes("/api/v1/records")) {
                reads.push(request.url())
            }
        })

        await dragOn(page, 0.25, 0.55)
        await waitForZoom(page, before)

        // the view narrows to the drawn range...
        await expect(page.locator(".timeline-label")).toContainText("zoomed")

        // ...and nothing else: the drag is a zoom, not a filter
        await expect(page.locator(".timeframe-chip")).toContainText("All time")
        await expect(page.locator(".timeline-filter")).toHaveCount(0)
        expect(await page.locator("table.table").first().getAttribute("data-rows")).toBe(rows)
        expect(reads.some(url => url.includes("from="))).toBe(false)
    })

    test("the view becomes the drawn range", async ({ page }) => {
        await openStillDemo(page)
        const before = await chartRange(page)
        const beforeSpan = before.to - before.from

        await dragOn(page, 0.2, 0.45)
        await waitForZoom(page, before)

        const after = await chartRange(page)
        const afterSpan = after.to - after.from

        // the drawn quarter of the chart is the new view
        expect(afterSpan / beforeSpan).toBeGreaterThan(0.2)
        expect(afterSpan / beforeSpan).toBeLessThan(0.3)
        expect(after.from).toBeGreaterThan(before.from)
        expect(after.to).toBeLessThan(before.to)
    })

    test("drawing again drills deeper", async ({ page }) => {
        await openStillDemo(page)
        const before = await chartRange(page)

        await dragOn(page, 0.2, 0.45)
        await waitForZoom(page, before)
        const first = await chartRange(page)

        await dragOn(page, 0.05, 0.3)
        await expect.poll(async () => {
            const now = await chartRange(page)

            return now.to - now.from
        }).toBeLessThan(first.to - first.from)
    })

    test("the wheel stretches the view around the pointer", async ({ page }) => {
        await openStillDemo(page)
        const before = await chartRange(page)

        await dragOn(page, 0.2, 0.45)
        await waitForZoom(page, before)
        const zoomed = await chartRange(page)

        const box = (await page.locator(".timeline").boundingBox())!
        await page.mouse.move(box.x + box.width * 0.5, box.y + box.height * 0.45)
        await page.mouse.wheel(0, 300)

        await expect.poll(async () => {
            const now = await chartRange(page)

            return now.to - now.from
        }).toBeGreaterThan(zoomed.to - zoomed.from)

        // the pointer's moment stays the middle of the view
        const after = await chartRange(page)
        const beforeMid = (zoomed.from + zoomed.to) / 2
        const afterMid = (after.from + after.to) / 2
        expect(Math.abs(afterMid - beforeMid)).toBeLessThan((after.to - after.from) * 0.05)
    })

    test("reset zoom restores the whole buffer in one click", async ({ page }) => {
        await openStillDemo(page)
        const whole = await chartRange(page)

        await dragOn(page, 0.2, 0.45)
        await waitForZoom(page, whole)
        await expect(page.locator(".timeline-reset-zoom")).toBeVisible()

        await page.locator(".timeline-reset-zoom").click()

        await expect(page.locator(".timeline-reset-zoom")).toHaveCount(0)
        await expect(page.locator(".timeline-label")).not.toContainText("zoomed")
        // the chart is the whole buffer again
        await expect.poll(async () => {
            const now = await chartRange(page)

            return Math.abs(now.to - now.from - (whole.to - whole.from))
        }).toBeLessThan(5000)
    })

    test("clearing the timeframe zooms all the way out", async ({ page }) => {
        await openStillDemo(page)

        await page.locator(".timeframe-chip").click()
        await page.locator(".presets").getByRole("button", { name: "Past 1 day", exact: true }).click()
        await expect(page.locator(".timeline-label")).toContainText("zoomed")

        await page.locator(".timeframe-clear").click()

        await expect(page.locator(".timeline-filter")).toHaveCount(0)
        await expect(page.locator(".timeline-reset-zoom")).toHaveCount(0)
        await expect(page.locator(".timeline-label")).not.toContainText("zoomed")
    })
})

test.describe("the minimap", () => {
    const openStillDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
        await page.waitForTimeout(800)
    }

    const dragOnChart = async (page: import("@playwright/test").Page, from: number, to: number) => {
        const chart = (await page.locator(".timeline").boundingBox())!
        const y = chart.y + chart.height * 0.4

        await page.mouse.move(chart.x + chart.width * from, y)
        await page.mouse.down()
        await page.mouse.move(chart.x + chart.width * to, y, { steps: 8 })
        await page.mouse.up()
    }

    /** The window box as fractions of the minimap. */
    const windowBox = async (page: import("@playwright/test").Page) =>
        page.evaluate(() => {
            const map = document.querySelector(".timeline-minimap")?.getBoundingClientRect()
            const win = document.querySelector(".timeline-minimap-window")?.getBoundingClientRect()

            if (!map || !win) {
                return null
            }

            return {
                left: ((win.x - map.x) / map.width) * 100,
                width: (win.width / map.width) * 100,
            }
        })

    test("draws the whole buffer under the chart", async ({ page }) => {
        await openStillDemo(page)

        await expect(page.locator(".timeline-minimap")).toBeVisible()
        expect(await page.locator(".timeline-minimap-bar").count()).toBeGreaterThan(60)
        // the rows on screen are banded on the map, wherever the view is
        await expect(page.locator(".timeline-minimap-rows")).toBeVisible()
        // unzoomed the view is the whole buffer: no window to draw
        await expect(page.locator(".timeline-minimap-window")).toHaveCount(0)
    })

    test("the window marks where the view sits", async ({ page }) => {
        await openStillDemo(page)

        await dragOnChart(page, 0.2, 0.5)

        // the drawn fifth-to-half is the window on the map
        await expect.poll(async () => (await windowBox(page))?.left ?? 0).toBeGreaterThan(17)
        await expect.poll(async () => (await windowBox(page))?.left ?? 100).toBeLessThan(23)

        const win = (await windowBox(page))!
        expect(win.left).toBeGreaterThan(17)
        expect(win.left).toBeLessThan(23)
        expect(win.width).toBeGreaterThan(27)
        expect(win.width).toBeLessThan(33)
    })

    test("clicking the minimap moves the view there", async ({ page }) => {
        await openStillDemo(page)

        await dragOnChart(page, 0.2, 0.5)
        await expect.poll(async () => (await windowBox(page))?.left ?? 0).toBeGreaterThan(10)
        const before = (await windowBox(page))!

        const map = (await page.locator(".timeline-minimap").boundingBox())!
        await page.mouse.click(map.x + map.width * 0.8, map.y + map.height / 2)

        // the view centres on the moment clicked, at the same zoom span
        await expect.poll(async () => (await windowBox(page))?.left ?? 0).toBeGreaterThan(65)

        const win = (await windowBox(page))!
        // the window keeps its width: a pan, not a zoom
        expect(win.width).toBeCloseTo(before.width, 0)
        expect(win.left + win.width / 2).toBeGreaterThan(77)
        expect(win.left + win.width / 2).toBeLessThan(83)
    })

    test("dragging the minimap pans the view along", async ({ page }) => {
        await openStillDemo(page)

        await dragOnChart(page, 0.2, 0.5)
        await expect.poll(async () => (await windowBox(page))?.left ?? 0).toBeGreaterThan(10)

        const map = (await page.locator(".timeline-minimap").boundingBox())!
        const y = map.y + map.height / 2
        await page.mouse.move(map.x + map.width * 0.3, y)
        await page.mouse.down()
        await page.mouse.move(map.x + map.width * 0.6, y, { steps: 8 })
        await page.mouse.up()

        await expect.poll(async () => {
            const win = await windowBox(page)

            return win ? win.left + win.width / 2 : 0
        }).toBeGreaterThan(57)
    })

    test("reset zoom leaves the whole map", async ({ page }) => {
        await openStillDemo(page)

        await dragOnChart(page, 0.2, 0.5)
        await expect(page.locator(".timeline-minimap-window")).toHaveCount(1)

        await page.locator(".timeline-reset-zoom").click()

        await expect(page.locator(".timeline-minimap-window")).toHaveCount(0)
        await expect(page.locator(".timeline-minimap-rows")).toBeVisible()
    })
})

test.describe("the chart follows the rows", () => {
    const openStillDemo = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 500)
        await page.getByRole("button", { name: "Stop" }).click()
        await page.waitForTimeout(800)
    }

    const dragOnChart = async (page: import("@playwright/test").Page, from: number, to: number) => {
        const chart = (await page.locator(".timeline").boundingBox())!
        const y = chart.y + chart.height * 0.4

        await page.mouse.move(chart.x + chart.width * from, y)
        await page.mouse.down()
        await page.mouse.move(chart.x + chart.width * to, y, { steps: 8 })
        await page.mouse.up()
    }

    test("rows already outside the view leave the chart where it is", async ({ page }) => {
        await openStillDemo(page)

        // zoom away from the newest rows: the edge marker says they are off it
        await dragOnChart(page, 0.2, 0.5)
        await expect(page.locator(".timeline-rows-marker.right")).toBeVisible()
        const before = await page.locator(".timeline").getAttribute("data-from-ts")

        // scrolling the table does not teleport the chart to them
        await page.locator(".right-col").evaluate(el => { el.scrollTop += 2400 })
        await page.waitForTimeout(900)

        expect(await page.locator(".timeline").getAttribute("data-from-ts")).toBe(before)
        await expect(page.locator(".timeline-rows-marker.right")).toBeVisible()
    })

    test("scrolling the rows across the edge slides the view along", async ({ page }) => {
        await openStillDemo(page)

        // put the rows on the chart first: the marker brings the view to them
        await dragOnChart(page, 0.2, 0.5)
        await page.locator(".timeline-rows-marker.right").click()
        await expect(page.locator(".timeline-reading")).toBeVisible()

        const before = await page.locator(".timeline").getAttribute("data-from-ts")

        // scroll the table older until the rows leave the view; the chart follows
        const scroller = page.locator(".right-col")
        let moved = false
        for (let step = 0; step < 20 && !moved; step++) {
            await scroller.evaluate(el => { el.scrollTop += 600 })
            await page.waitForTimeout(250)
            moved = (await page.locator(".timeline").getAttribute("data-from-ts")) !== before
        }

        expect(moved).toBe(true)
        await expect(page.locator(".timeline-reading")).toBeVisible()
    })

    test("a data refresh does not pull the chart away", async ({ page }) => {
        await openStillDemo(page)

        await dragOnChart(page, 0.2, 0.5)
        await expect(page.locator(".timeline-rows-marker.right")).toBeVisible()

        // new rows arrive at the head and the table's rows move with them
        await page.getByRole("button", { name: "Add 100 messages" }).click()
        await page.waitForTimeout(1200)

        // the chart stays where the user put it: only the table's own
        // scrolling moves it
        await expect(page.locator(".timeline-rows-marker.right")).toBeVisible()
    })
})

test.describe("time axis", () => {
    const tickLabels = async (page: import("@playwright/test").Page) =>
        page.locator(".timeline-tick").allInnerTexts()

    const dragOn = async (page: import("@playwright/test").Page, from: number, to: number) => {
        const chart = (await page.locator(".timeline").boundingBox())!
        const y = chart.y + chart.height * 0.55

        await page.mouse.move(chart.x + chart.width * from, y)
        await page.mouse.down()
        await page.mouse.move(chart.x + chart.width * to, y, { steps: 8 })
        await page.mouse.up()
    }

    test("marks the whole buffer with dates", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 0)

        const labels = await tickLabels(page)

        expect(labels.length).toBeGreaterThanOrEqual(4)
        expect(labels.length).toBeLessThanOrEqual(12)
        // two months of data: month and day, not a clock
        expect(labels.join(" ")).toMatch(/[A-Z][a-z]{2} \d{2}/)
        expect(labels.join(" ")).not.toMatch(/\d{2}:\d{2}/)
    })

    test("keeps the checkpoints inside the chart", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 0)

        const chart = (await page.locator(".timeline").boundingBox())!

        for (const tick of await page.locator(".timeline-tick").all()) {
            const box = (await tick.boundingBox())!

            expect(box.x).toBeGreaterThanOrEqual(chart.x - 2)
            expect(box.x + box.width).toBeLessThanOrEqual(chart.x + chart.width + 2)
        }
    })

    test("switches to clock times as the chart zooms in", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 0)

        expect((await tickLabels(page)).join(" ")).not.toMatch(/\d{2}:\d{2}/)

        // drill twice: the same width now covers hours instead of months
        await dragOn(page, 0.42, 0.52)
        await dragOn(page, 0.05, 0.3)

        const labels = await tickLabels(page)

        expect(labels.length).toBeGreaterThanOrEqual(3)
        expect(labels.join(" ")).toMatch(/\d{2}:\d{2}/)
    })

    test("does not crowd the axis on a narrow chart", async ({ page }) => {
        await page.setViewportSize({ width: 700, height: 800 })
        await page.goto("/?demo")
        await waitForRows(page, 0)

        const labels = await tickLabels(page)
        const chart = await page.locator(".timeline").boundingBox()

        expect(labels.length).toBeGreaterThanOrEqual(2)

        // labels must not overlap: each starts after the previous one ends
        const boxes = await Promise.all((await page.locator(".timeline-tick").all()).map(t => t.boundingBox()))
        for (let i = 1; i < boxes.length; i++) {
            expect(boxes[i]!.x).toBeGreaterThanOrEqual(boxes[i - 1]!.x + boxes[i - 1]!.width - 1)
        }

        expect(boxes[boxes.length - 1]!.x + boxes[boxes.length - 1]!.width).toBeLessThanOrEqual(chart!.x + chart!.width + 2)
    })
})
