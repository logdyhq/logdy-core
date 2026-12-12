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

    test("dragging selects a timeframe", async ({ page }) => {
        const chart = page.locator(".timeline")
        const box = await chart.boundingBox()
        expect(box).not.toBeNull()

        const request = page.waitForRequest(url => {
            if (!url.url().includes("/api/v1/records")) {
                return false
            }
            const params = new URLSearchParams(url.url().split("?")[1])

            // the timeframe travels as from/to bounds, not as query terms
            return params.get("from") !== null
        })

        const y = box!.y + box!.height / 2
        await page.mouse.move(box!.x + box!.width * 0.2, y)
        await page.mouse.down()
        await page.mouse.move(box!.x + box!.width * 0.7, y, { steps: 8 })
        await page.mouse.up()

        const filtered = await request
        const params = new URLSearchParams(filtered.url().split("?")[1])

        expect(params.get("from")).toBeTruthy()
        expect(params.get("q") ?? "").not.toContain("ts >=")
        expect(params.get("to")).toBeTruthy()

        // the selection is visible twice: on the chart and in the toolbar chip
        await expect(page.locator(".timeline-selection")).toHaveCount(1)
        await expect(page.locator(".timeframe-chip")).toHaveClass(/active/)
    })

    test("the selection band disappears when the timeframe is cleared", async ({ page }) => {
        const chart = page.locator(".timeline")
        const box = await chart.boundingBox()

        await page.mouse.move(box!.x + box!.width * 0.3, box!.y + box!.height / 2)
        await page.mouse.down()
        await page.mouse.move(box!.x + box!.width * 0.8, box!.y + box!.height / 2, { steps: 8 })
        await page.mouse.up()

        await expect(page.locator(".timeline-selection")).toHaveCount(1)

        await page.locator(".timeframe-clear").click()

        await expect(page.locator(".timeline-selection")).toHaveCount(0)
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

test.describe("window manipulation", () => {
    const band = async (page: import("@playwright/test").Page) => {
        const element = page.locator(".timeline-selection")
        await expect(element).toHaveCount(1)

        const box = (await element.boundingBox())!
        const chart = (await page.locator(".timeline").boundingBox())!

        return {
            left: (box.x - chart.x) / chart.width,
            width: box.width / chart.width,
        }
    }

    const dragOn = async (page: import("@playwright/test").Page, from: number, to: number) => {
        const chart = (await page.locator(".timeline").boundingBox())!
        const y = chart.y + chart.height / 2

        await page.mouse.move(chart.x + chart.width * from, y)
        await page.mouse.down()
        await page.mouse.move(chart.x + chart.width * to, y, { steps: 8 })
        await page.mouse.up()
    }

    test("dragging inside the window draws a new region there", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 0)

        await dragOn(page, 0.2, 0.4)
        const created = await band(page)
        const rangeBefore = await chartRange(page)

        // a drag that starts *inside* the window is a new selection, not a move
        await dragOn(page, 0.35, 0.55)
        const rangeAfter = await chartRange(page)

        expect(rangeAfter.to - rangeAfter.from).toBeLessThan(rangeBefore.to - rangeBefore.from)
        expect(Math.abs((await band(page)).width - created.width)).toBeLessThan(0.05)
    })

    test("the horizontal grip slides the window", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 0)

        await dragOn(page, 0.2, 0.4)

        const rangeBefore = await chartRange(page)
        const grip = (await page.locator(".timeline-grip").boundingBox())!

        await page.mouse.move(grip.x + grip.width / 2, grip.y + grip.height / 2)
        await page.mouse.down()
        await page.mouse.move(grip.x + grip.width / 2 + 150, grip.y + grip.height / 2, { steps: 8 })
        await page.mouse.up()

        // the window paned: the chart contains later time, and the window is back
        // in the middle of it
        await expect.poll(async () => (await chartRange(page)).from).toBeGreaterThan(rangeBefore.from)
        expect(await bandWidth(page)).toBeGreaterThan(0.45)
        expect(await bandWidth(page)).toBeLessThan(0.6)
    })

    test("dragging an edge resizes the window and keeps the other edge", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 0)

        await dragOn(page, 0.2, 0.4)
        await page.locator(".timeline-zoom-out").click()
        await expect.poll(async () => (await band(page)).width).toBeLessThan(0.9)

        const created = await band(page)
        const chipBefore = (await page.locator(".timeframe-chip").innerText()).split("–")[0].trim()

        // pull the right handle further right
        await dragOn(page, created.left + created.width, created.left + created.width + 0.15)
        const resized = await band(page)
        const chipAfter = (await page.locator(".timeframe-chip").innerText()).split("–")[0].trim()

        expect(chipAfter).toBe(chipBefore)
        expect(resized.width).not.toBeCloseTo(created.width, 2)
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
    const setup = async (page: import("@playwright/test").Page) => {
        await page.goto("/?demo")
        await waitForRows(page, 0)

        const box = (await page.locator(".timeline").boundingBox())!
        // above the grip row (it sits at the bottom of the window) but inside the band
        const y = box.y + box.height * 0.4

        // create a window so there is something to grab, then zoom back out so the
        // band is narrower than the chart and there is empty space beside it
        await page.mouse.move(box.x + box.width * 0.2, y)
        await page.mouse.down()
        await page.mouse.move(box.x + box.width * 0.45, y, { steps: 6 })
        await page.mouse.up()

        await page.locator(".timeline-zoom-out").click()
        await expect.poll(async () => {
            const band = await page.locator(".timeline-selection").boundingBox()

            return band ? band.width / box.width : 0
        }).toBeLessThan(0.9)

        return { box, y }
    }

    const cursorAt = async (page: import("@playwright/test").Page, x: number, y: number) => {
        await page.mouse.move(x, y)

        return page.evaluate(([px, py]) => {
            const element = document.elementFromPoint(px, py)

            return element ? getComputedStyle(element).cursor : ""
        }, [x, y])
    }

    test("shows a drag cursor on the window and resize cursors on its edges", async ({ page }) => {
        const { box, y } = await setup(page)

        // inside the window is a drawing area; the grip in it carries the move
        const bandBox = (await page.locator(".timeline-selection").boundingBox())!
        const toChart = (x: number) => box.x + ((x - box.x) / box.width) * box.width

        expect(await cursorAt(page, bandBox.x + bandBox.width / 2, y)).toBe("crosshair")
        expect(await cursorAt(page, bandBox.x + 1, y)).toBe("ew-resize")
        expect(await cursorAt(page, bandBox.x + bandBox.width - 1, y)).toBe("ew-resize")
        expect(await cursorAt(page, toChart(box.x + box.width * 0.04), y)).toBe("crosshair")

        const grip = (await page.locator(".timeline-grip").boundingBox())!
        expect(await cursorAt(page, grip.x + grip.width / 2, grip.y + grip.height / 2)).toBe("grab")
    })

    test("shows the dates of both edges while dragging", async ({ page }) => {
        const { box, y } = await setup(page)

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

const bandWidth = async (page: import("@playwright/test").Page) => {
    const band = (await page.locator(".timeline-selection").boundingBox())!
    const chart = (await page.locator(".timeline").boundingBox())!

    return band.width / chart.width
}

const chartRange = async (page: import("@playwright/test").Page) => {
    const chart = page.locator(".timeline")

    return {
        from: Number(await chart.getAttribute("data-from-ts")),
        to: Number(await chart.getAttribute("data-to-ts")),
    }
}

test.describe("zoom to selection", () => {
    const dragOn = async (page: import("@playwright/test").Page, from: number, to: number) => {
        const chart = (await page.locator(".timeline").boundingBox())!
        const y = chart.y + chart.height * 0.7

        await page.mouse.move(chart.x + chart.width * from, y)
        await page.mouse.down()
        await page.mouse.move(chart.x + chart.width * to, y, { steps: 8 })
        await page.mouse.up()
    }

    test("selecting zooms the chart into the selection", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 0)

        const before = await chartRange(page)

        await dragOn(page, 0.2, 0.45)

        // the chart zooms adaptively: the selection keeps half the width so there
        // is context to move it in, and it stays centred
        await expect(page.locator(".timeline-label")).toContainText("zoomed")
        await expect(page.locator(".timeline-zoom-out")).toBeVisible()

        const width = await bandWidth(page)
        expect(width).toBeGreaterThan(0.45)
        expect(width).toBeLessThan(0.6)

        const after = await chartRange(page)
        expect(after.from).toBeGreaterThan(before.from)
        expect(after.to).toBeLessThan(before.to)
    })

    test("selecting again drills deeper", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 0)

        await dragOn(page, 0.2, 0.45)
        const first = await chartRange(page)

        // a new selection starts in the context area, not on the band (that would
        // move it)
        await dragOn(page, 0.05, 0.3)
        const second = await chartRange(page)

        // the second selection is a slice of the first, so the view is narrower.
        // Near an edge it may reach past the previous frame: that data exists.
        expect(second.to - second.from).toBeLessThan(first.to - first.from)
    })

    test("zooming out stretches the view so the old one fills most of it", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 0)

        await dragOn(page, 0.2, 0.45)
        const zoomed = await chartRange(page)

        await page.locator(".timeline-zoom-out").click()

        // the previous view keeps about 77.5% of the new width: a 1.3x stretch
        const stretched = await chartRange(page)
        const grown = (stretched.to - stretched.from) / (zoomed.to - zoomed.from)

        expect(grown).toBeGreaterThan(1.2)
        expect(grown).toBeLessThan(1.4)

        // and the window is still there, no longer half the chart
        expect(await bandWidth(page)).toBeGreaterThan(0.3)
        expect(await bandWidth(page)).toBeLessThan(0.45)
    })

    test("reset zoom restores the whole buffer in one click", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 0)

        await dragOn(page, 0.2, 0.45)
        await expect(page.locator(".timeline-reset-zoom")).toBeVisible()

        await page.locator(".timeline-reset-zoom").click()

        // one click, and both the window and the time filter are gone
        await expect(page.locator(".timeline-selection")).toHaveCount(0)
        await expect(page.locator(".timeline-zoom-out")).toHaveCount(0)
        await expect(page.locator(".timeline-reset-zoom")).toHaveCount(0)
        await expect(page.locator(".timeframe-chip")).toContainText("All time")
    })

    test("clearing the timeframe zooms all the way out", async ({ page }) => {
        await page.goto("/?demo")
        await waitForRows(page, 0)

        await dragOn(page, 0.2, 0.45)
        await page.locator(".timeframe-clear").click()

        await expect(page.locator(".timeline-selection")).toHaveCount(0)
        await expect(page.locator(".timeline-zoom-out")).toHaveCount(0)
        await expect(page.locator(".timeline-label")).not.toContainText("zoomed")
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
