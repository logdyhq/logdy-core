<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from "vue"
import type { Histogram } from "../data"
import {
    TimelineSelection,
    barHeights,
    bucketCountInRange,
    chartBarHeight,
    formatBucketRange,
    formatTimelineEdge,
    groupColor,
    stackSegments,
    axisTicks,
    fractionToTs,
    viewRangeOf,
    tsToFraction,
} from "../timeline"
import { formatGroupValue, ORIGIN_GROUP } from "../origins"
import Dropdown from "./Dropdown.vue"

const props = defineProps<{
    histogram: Histogram | null
    /** The pinned bar count, 0 for automatic. */
    bucketOverride: number
    /** True when the chart is drawing a zoomed window, not the whole buffer. */
    zoomed: boolean
    /** The time span of the rows on screen, and how many there are. */
    visible: { from: number, to: number, count: number } | null
    /** Records matching the query inside the selected window (0: not known yet). */
    windowCount: number
    /** Current timeframe, in seconds (0 = open ended). */
    from: number
    to: number
    /** The facet the bars are split by, or null for one series. */
    groupBy: string | null
    /** Facet names the picker can offer. */
    facetNames: string[]
    /** How tall the chart is, in pixels. */
    chartHeight: number
    /** The whole buffer at the width-driven bucket count: the minimap's shape. */
    overview: Histogram | null
}>()

const emit = defineEmits<{
    /** A drag across the chart: zoom the view to this range (ms). Not a filter. */
    (e: "zoom", range: { from: number, to: number }): void
    /** The wheel: zoom around a moment (ms) by a factor (< 1 in, > 1 out). */
    (e: "zoomstep", step: { anchorMs: number, factor: number }): void
    /** Back to the whole buffer. */
    (e: "resetzoom"): void
    /** The rows on screen are off the view: bring the view to them. */
    (e: "rows"): void
    /** A click or drag on the minimap: centre the view on that moment (ms). */
    (e: "pan", ts: number): void
    /** A press without a drag: put the table window at that time (ms). */
    (e: "bar", ts: number): void
    /** The chart width, so the parent can ask for as many bars as fit. */
    (e: "width", width: number): void
    /** An explicit bar count; 0 means "as many as fit". */
    (e: "buckets", buckets: number): void
    /** Split the bars by this facet (null: one series). */
    (e: "group", name: string | null): void
    /** The height the user dragged to. */
    (e: "height", height: number): void
}>()

const BUCKET_CHOICES = [0, 30, 60, 120, 250]

const root = ref<HTMLElement>()
const width = ref<number>(0)

// The chart is as wide as its container; how many bars it shows is a function of
// that width unless the user pinned a count.
const observer = new ResizeObserver(entries => {
    for (const entry of entries) {
        const next = entry.contentRect.width
        if (Math.abs(next - width.value) >= 4) {
            width.value = next
            emit("width", next)
        }
    }
})

onMounted(() => {
    if (root.value) {
        observer.observe(root.value)
    }
})

onBeforeUnmount(() => observer.disconnect())

const bucketOptions = computed(() =>
    BUCKET_CHOICES.map(choice => ({
        value: String(choice),
        label: choice === 0 ? "auto bars" : choice + " bars",
    })))

const onBucketChoice = (value: string) => {
    emit("buckets", Number(value))
}

const barHeight = computed(() => chartBarHeight(props.chartHeight))
const scaled = computed(() => barHeights(props.histogram?.counts ?? [], barHeight.value))

/**
 * Records in the timeframe (when the chip filter is on) or in the charted view
 * (when it is not).
 *
 * The bars cover the whole view; the sidebar facets describe the filtered
 * window, and the chart has to agree with them or the two numbers look like a
 * contradiction.
 */
const windowMatched = computed(() => {
    const histogram = props.histogram

    if (!histogram) {
        return 0
    }
    if (!filtered.value) {
        return histogram.matched
    }

    // the facet read is exact; the buckets are the fallback while it is in flight
    if (props.windowCount > 0) {
        return props.windowCount
    }

    const band = filterBand.value
    if (!band) {
        return histogram.matched
    }

    const span = histogram.lastTs - histogram.firstTs
    const from = histogram.firstTs + band.from * span
    const to = histogram.firstTs + band.to * span

    return bucketCountInRange(histogram.counts, histogram.firstTs, histogram.bucketMs, from, to)
})

const hasData = computed(() => {
    const histogram = props.histogram

    // A buffer can hold many records inside a single millisecond (a file read
    // takes microseconds per line), so an empty time range does not mean no data.
    return Boolean(histogram && histogram.counts.length > 0 && (histogram.scanned > 0 || histogram.lastTs > 0))
})

const barWidthPercent = computed(() => {
    const bars = props.histogram?.counts.length ?? 0

    return bars > 0 ? 100 / bars : 0
})

/** The timeframe filter (the chip in the top bar) as fractions of the charted
 *  view, or null when no filter is set. It is drawn as a quiet tint, not a
 *  control: the filter belongs to the chip. */
const filterBand = computed<TimelineSelection | null>(() => {
    const histogram = props.histogram

    if (!histogram || !hasData.value || (props.from <= 0 && props.to <= 0)) {
        return null
    }

    const start = props.from > 0 ? props.from * 1000 : histogram.firstTs
    const end = props.to > 0 ? props.to * 1000 : histogram.lastTs

    const from = tsToFraction(start, histogram.firstTs, histogram.lastTs)
    const to = tsToFraction(end, histogram.firstTs, histogram.lastTs)

    return { from: Math.min(from, to), to: Math.max(from, to) }
})

/** True when a timeframe filter narrows the reads. */
const filtered = computed(() => props.from > 0 || props.to > 0)

const bandOf = (selection: TimelineSelection | null) => {
    if (!selection) {
        return null
    }

    return {
        left: Math.min(selection.from, selection.to) * 100,
        width: Math.max(0.4, Math.abs(selection.to - selection.from) * 100),
    }
}

const filterBox = computed(() => bandOf(filterBand.value))

// A drag across the chart draws a zoom range. A press without a drag is a
// click, and that moves the table window instead (handled on pointer up).
const drag = ref<{ anchor: number } | null>(null)
const dragAt = ref(0)

// Pointer capture is taken only once the pointer really moves: capturing on
// pointerdown would retarget the click and the bar's click would be lost.
const capture = ref<{ id: number, x: number, taken: boolean } | null>(null)

const dragSelection = computed<TimelineSelection | null>(() => {
    if (!drag.value) {
        return null
    }

    return { from: Math.min(drag.value.anchor, dragAt.value), to: Math.max(drag.value.anchor, dragAt.value) }
})

const dragBox = computed(() => bandOf(dragSelection.value))

const fractionFor = (event: { clientX: number }): number => {
    const box = root.value?.getBoundingClientRect()
    if (!box || box.width === 0) {
        return 0
    }

    return Math.min(1, Math.max(0, (event.clientX - box.left) / box.width))
}

const onPointerDown = (event: PointerEvent) => {
    if (!hasData.value) {
        return
    }

    // The controls live inside the chart. Capturing the pointer here would steal
    // their click (the button never receives it), so let them handle their own.
    if ((event.target as HTMLElement)?.closest?.(".timeline-controls")) {
        return
    }

    const fraction = fractionFor(event)
    drag.value = { anchor: fraction }
    dragAt.value = fraction
    capture.value = { id: event.pointerId, x: event.clientX, taken: false }
}

const onPointerMove = (event: PointerEvent) => {
    if (!drag.value) {
        return
    }

    if (capture.value && !capture.value.taken && Math.abs(event.clientX - capture.value.x) > 4) {
        root.value?.setPointerCapture(capture.value.id)
        capture.value.taken = true
    }

    dragAt.value = fractionFor(event)
}

const onPointerUp = (event: PointerEvent) => {
    const histogram = props.histogram
    const state = drag.value
    const selection = dragSelection.value
    const pointerCapture = capture.value

    drag.value = null
    capture.value = null

    if (pointerCapture?.taken) {
        try {
            root.value?.releasePointerCapture(pointerCapture.id)
        } catch {
            // the pointer is already gone; nothing to release
        }
    }

    if (!histogram || !state || !selection) {
        return
    }

    if (Math.abs(selection.to - selection.from) < 0.005) {
        // A press without a drag is a click, not a sliver zoom: move the table
        // window to the time under the pointer.
        const fraction = fractionFor(event)
        const span = histogram.lastTs - histogram.firstTs

        emit("bar", Math.round(histogram.firstTs + fraction * span))

        return
    }

    emit("zoom", viewRangeOf(selection, histogram.firstTs, histogram.lastTs))
}

/**
 * The wheel zooms the view around the moment under the pointer: the anchor
 * keeps its place while the rest of the chart stretches. A burst of wheel
 * events is coalesced into one chart read in the store.
 */
const onWheel = (event: WheelEvent) => {
    if (!hasData.value || drag.value) {
        return
    }

    // the dropdowns and the reset chip own their wheel
    if ((event.target as HTMLElement)?.closest?.(".timeline-controls")) {
        return
    }

    const histogram = props.histogram
    if (!histogram) {
        return
    }

    const span = histogram.lastTs - histogram.firstTs
    if (span <= 0) {
        return
    }

    event.preventDefault()

    const anchorMs = Math.round(histogram.firstTs + fractionFor(event) * span)
    // lines (Firefox) and pages are not pixels; bring them to one scale
    const delta = event.deltaMode === 1 ? event.deltaY * 16 : event.deltaMode === 2 ? event.deltaY * 400 : event.deltaY
    const factor = Math.min(2, Math.max(0.5, Math.exp(delta * 0.0015)))

    emit("zoomstep", { anchorMs, factor })
}

/**
 * The bars the rows on screen fall into.
 *
 * The chart marks the buckets the viewport is reading, so scrolling moves a
 * highlight along bars that keep their size — a mark that never changes width,
 * only position.
 */
const activeBars = computed(() => {
    const histogram = props.histogram
    const visible = props.visible
    const active = new Set<number>()

    if (!histogram || !visible || histogram.bucketMs <= 0 || histogram.counts.length === 0) {
        return active
    }

    const buckets = histogram.counts.length
    const first = Math.max(0, Math.floor((visible.from - histogram.firstTs) / histogram.bucketMs))
    const last = Math.min(buckets - 1, Math.floor((visible.to - histogram.firstTs) / histogram.bucketMs))

    for (let index = first; index <= last; index++) {
        active.add(index)
    }

    return active
})

// While dragging, the two edges say which times they are on: the chart is a time
// picker, and a zoom without dates is guesswork.
const dragLabels = computed(() => {
    const histogram = props.histogram
    const current = dragSelection.value

    if (!histogram || !drag.value || !current) {
        return null
    }

    const fromTs = fractionToTs(current.from, histogram.firstTs, histogram.lastTs)
    const toTs = fractionToTs(current.to, histogram.firstTs, histogram.lastTs)
    const span = Math.abs(toTs - fromTs)

    return {
        from: formatTimelineEdge(fromTs, span),
        to: formatTimelineEdge(toTs, span),
        fromLeft: Math.min(94, Math.max(6, current.from * 100)),
        toLeft: Math.min(94, Math.max(6, current.to * 100)),
    }
})

/**
 * The time axis: checkpoints at round times, as many as fit the width.
 *
 * They are the chart's map: the zoom level decides whether a checkpoint says
 * "Nov 3" or "14:30", so the same axis works for two months and for ten minutes.
 */
const ticks = computed(() => {
    const histogram = props.histogram
    if (!histogram || !hasData.value) {
        return []
    }

    return axisTicks(histogram.firstTs, histogram.lastTs, width.value || 800)
})

/** Keeps the first and last labels inside the chart. */
const tickLeft = (fraction: number): string => `${Math.min(98, Math.max(2, fraction * 100))}%`

const tickTitle = (ts: number): string => new Date(ts).toLocaleString()

/**
 * The stacked pieces of one bar, bottom first.
 *
 * Colours come from the series order, so a value keeps its colour from bar to bar
 * even where another value is missing.
 */
const segmentsOf = (index: number): { value: string, count: number, height: number, color: string }[] => {
    const histogram = props.histogram
    const height = scaled.value[index] ?? 0

    if (!histogram || histogram.groups.length === 0) {
        return []
    }

    return stackSegments(histogram.groups, index, height)
}

/** True when the chart is drawing one bar per bucket split into series. */
const grouped = computed(() => (props.histogram?.groups.length ?? 0) > 0)

const LEGEND_LIMIT = 6

// The tooltip names the values, but a colour needs a key before anybody hovers.
const legendItems = computed(() =>
    (props.histogram?.groups ?? []).slice(0, LEGEND_LIMIT).map((group, index) => ({
        value: formatGroupValue(props.groupBy, group.value),
        color: groupColor(index),
    })),
)

const hiddenGroups = computed(() => Math.max(0, (props.histogram?.groups.length ?? 0) - LEGEND_LIMIT))

// The remembered facet must be an option even before the facet list arrives, or
// the select cannot show it and the choice silently resets. Origins is always
// an option: records carry their origin whether the buffer defines facets or not.
const groupChoices = computed(() => {
    const names = props.facetNames.filter(name => name !== props.groupBy)
    const choices = props.groupBy ? [props.groupBy, ...names] : names

    return choices.includes(ORIGIN_GROUP) ? choices : [...choices, ORIGIN_GROUP]
})

// Hovering a bar explains it: how many lines it holds and which time range it
// is. The tip hangs beside the bar, never over the pointer that is on it.
const HOVER_GAP_PX = 6

const hover = ref<{
    index: number
    count: number
    range: string
    /** The edge the tip hangs from, as a percentage of the chart width. */
    at: number
    side: "left" | "right"
    series: { value: string, count: number, color: string }[]
} | null>(null)

const tooltip = ref<HTMLElement>()

/**
 * Where the tip goes for a bar: beside it, in the direction that has room, and
 * always inside the chart. Right is tried first; a bar near the right edge
 * flips the tip to its left, so the cursor stays on the bar it is pointing at.
 */
const hoverPlace = (index: number): { at: number, side: "left" | "right" } => {
    const histogram = props.histogram
    if (!histogram) {
        return { at: 50, side: "right" }
    }

    const bars = Math.max(1, histogram.counts.length)
    const chartWidth = width.value > 0 ? width.value : 800
    const stepPx = chartWidth / bars
    const centrePx = (index + 0.5) * stepPx
    const tipWidth = tooltip.value?.offsetWidth ?? 220
    const margin = 4

    const rightAnchor = centrePx + stepPx / 2 + HOVER_GAP_PX
    const leftAnchor = centrePx - stepPx / 2 - HOVER_GAP_PX
    const fitsRight = rightAnchor + tipWidth <= chartWidth - margin
    const fitsLeft = leftAnchor - tipWidth >= margin

    if (fitsRight || (!fitsLeft && centrePx < chartWidth / 2)) {
        // hang from the bar's right edge, pulled back inside the chart if needed
        const at = Math.min(rightAnchor, chartWidth - margin - tipWidth)

        return { at: (at / chartWidth) * 100, side: "right" }
    }

    const at = Math.max(leftAnchor, margin + tipWidth)

    return { at: (at / chartWidth) * 100, side: "left" }
}

const onBarEnter = (index: number) => {
    const histogram = props.histogram
    if (!histogram) {
        return
    }

    const stack = segmentsOf(index)

    hover.value = {
        index,
        count: histogram.counts[index] ?? 0,
        series: stack.map(segment => ({
            value: formatGroupValue(props.groupBy, segment.value),
            count: segment.count,
            color: segment.color,
        })),
        range: formatBucketRange(index, histogram.firstTs, histogram.bucketMs),
        ...hoverPlace(index),
    }

    // the tip's width follows its content (the series rows): once it is on the
    // page, take the side that actually fits rather than the estimated one
    void nextTick(() => {
        if (hover.value?.index !== index) {
            return
        }

        hover.value = { ...hover.value, ...hoverPlace(index) }
    })
}

const onBarLeave = () => {
    hover.value = null
}

// The chart's height is a drag on its bottom edge.
let resizeFrom: { y: number, height: number } | null = null

const onResizeStart = (event: PointerEvent) => {
    resizeFrom = { y: event.clientY, height: props.chartHeight }
    ;(event.target as HTMLElement).setPointerCapture(event.pointerId)
    window.addEventListener("pointermove", onResizeMove)
    window.addEventListener("pointerup", onResizeEnd)
}

const onResizeMove = (event: PointerEvent) => {
    if (!resizeFrom) {
        return
    }

    // The divider follows the pointer: dragging it down gives the chart more
    // room, dragging it up takes room away. The old version inverted this, so the
    // edge ran away from the cursor at twice the speed it was dragged.
    emit("height", resizeFrom.height + (event.clientY - resizeFrom.y))
}

const onResizeEnd = () => {
    resizeFrom = null
    window.removeEventListener("pointermove", onResizeMove)
    window.removeEventListener("pointerup", onResizeEnd)
}

const onResizeKey = (event: KeyboardEvent) => {
    if (event.key !== "ArrowUp" && event.key !== "ArrowDown") {
        return
    }

    event.preventDefault()
    // the arrow keys follow the divider too
    emit("height", props.chartHeight + (event.key === "ArrowDown" ? 16 : -16))
}

onBeforeUnmount(() => {
    window.removeEventListener("pointermove", onResizeMove)
    window.removeEventListener("pointerup", onResizeEnd)
})

const groupOptions = computed(() => {
    const options = [{ value: "", label: "one colour" }, ...groupChoices.value.map(name => ({ value: name, label: `by ${name}` }))]

    return options
})

/**
 * The chart marks the buckets the rows on screen cover, zoomed or not: a
 * page is usually a slice of the window it sits in, and the highlight says
 * where in the view the table is reading.
 */
const previewing = computed(() => activeBars.value.size > 0)

/**
 * The exact time span the rows on screen cover, as a fraction of the axis.
 * The bars are whole buckets (ten minutes wide, say) while the rows may span
 * two minutes: the band is the precise mark, and it moves smoothly with the
 * scroll instead of snapping between buckets.
 *
 * It is never thinner than a few pixels and never hangs past the right edge:
 * a screenful of a three-hour buffer is 0.04% of a week's chart, and a mark
 * that is a hairline nobody can see is not a mark.
 */
const READING_MIN_PX = 8

const readingBand = computed(() => {
    const histogram = props.histogram
    const visible = props.visible
    if (!histogram || !visible || !previewing.value || histogram.lastTs <= histogram.firstTs) {
        return null
    }

    const span = histogram.lastTs - histogram.firstTs
    const from = Math.min(1, Math.max(0, (visible.from - histogram.firstTs) / span))
    const to = Math.min(1, Math.max(0, (visible.to - histogram.firstTs) / span))

    const chartWidth = width.value > 0 ? width.value : 800
    const share = Math.max(READING_MIN_PX / chartWidth, to - from)
    // keep the mark inside the chart at both ends instead of clipping it away
    const left = Math.min(Math.max(0, from), Math.max(0, 1 - share))

    return {
        left: `${(left * 100).toFixed(3)}%`,
        width: `${(share * 100).toFixed(3)}%`,
    }
})

/**
 * Which sides of the charted view the rows on screen run past.
 *
 * A zoom is a view of one stretch of the buffer while the table keeps reading
 * wherever it is, so the rows are often outside it. The band clamps to the
 * edge; these drive the edge marker so the highlight is never silently gone.
 */
const rowsOffView = computed(() => {
    const histogram = props.histogram
    const visible = props.visible

    if (!histogram || !visible || histogram.lastTs <= histogram.firstTs) {
        return { before: false, after: false }
    }

    return {
        before: visible.from < histogram.firstTs,
        after: visible.to > histogram.lastTs,
    }
})

const onGroupChoice = (value: string) => {
    emit("group", value.length > 0 ? value : null)
}

// The minimap: the whole buffer under the chart, so a zoomed view has a place
// on the map. Its window is the current view, its band the rows on screen.
const MINIMAP_HEIGHT = 10
const MINIMAP_WINDOW_MIN_PX = 4

const minimapBars = computed(() => barHeights(props.overview?.counts ?? [], MINIMAP_HEIGHT))

/** A span in the buffer's coordinates, as a box on the minimap. */
const minimapBox = (fromTs: number, toTs: number, minPx: number) => {
    const overview = props.overview
    if (!overview || overview.lastTs <= overview.firstTs) {
        return null
    }

    const span = overview.lastTs - overview.firstTs
    const chartWidth = width.value > 0 ? width.value : 800
    const from = Math.min(1, Math.max(0, (fromTs - overview.firstTs) / span))
    const to = Math.min(1, Math.max(0, (toTs - overview.firstTs) / span))
    const share = Math.max(minPx / chartWidth, to - from)
    const left = Math.min(from, Math.max(0, 1 - share))

    return { left: `${(left * 100).toFixed(3)}%`, width: `${(share * 100).toFixed(3)}%` }
}

/** The view's window on the minimap; the whole map when nothing is zoomed. */
const minimapWindow = computed(() => {
    const histogram = props.histogram
    if (!histogram || !props.zoomed) {
        return null
    }

    return minimapBox(histogram.firstTs, histogram.lastTs, MINIMAP_WINDOW_MIN_PX)
})

/** The rows on screen, wherever the view is — the band never leaves the map. */
const minimapRows = computed(() => {
    const visible = props.visible
    if (!visible) {
        return null
    }

    return minimapBox(visible.from, visible.to, 2)
})

const minimapDown = ref(false)

const minimapTime = (event: { clientX: number }): number | null => {
    const overview = props.overview
    const box = root.value?.querySelector(".timeline-minimap")?.getBoundingClientRect()
    if (!overview || !box || box.width === 0 || overview.lastTs <= overview.firstTs) {
        return null
    }

    const fraction = Math.min(1, Math.max(0, (event.clientX - box.left) / box.width))

    return Math.round(overview.firstTs + fraction * (overview.lastTs - overview.firstTs))
}

// The minimap is a navigator, not a second chart: pressing it takes the view
// to the time under the pointer, dragging keeps it there.
const onMinimapDown = (event: PointerEvent) => {
    const ts = minimapTime(event)
    if (ts === null) {
        return
    }

    minimapDown.value = true
    ;(event.currentTarget as HTMLElement).setPointerCapture(event.pointerId)
    emit("pan", ts)
}

const onMinimapMove = (event: PointerEvent) => {
    if (!minimapDown.value) {
        return
    }

    const ts = minimapTime(event)
    if (ts !== null) {
        emit("pan", ts)
    }
}

const onMinimapUp = (event: PointerEvent) => {
    if (!minimapDown.value) {
        return
    }

    minimapDown.value = false
    try {
        ;(event.currentTarget as HTMLElement).releasePointerCapture(event.pointerId)
    } catch {
        // the pointer is already gone
    }
}
</script>

<template>
    <div class="timeline" ref="root" :class="{ dragging: drag !== null, empty: !hasData }"
        :style="{ height: chartHeight + 'px' }" :data-height="chartHeight"
        :data-from-ts="histogram?.firstTs ?? 0" :data-to-ts="histogram?.lastTs ?? 0" @pointerdown="onPointerDown"
        @pointermove="onPointerMove" @pointerup="onPointerUp" @pointercancel="onPointerUp" @wheel="onWheel">
        <div class="timeline-bars" v-if="hasData" :class="{ 'has-preview': previewing }" :style="{ height: barHeight + 'px' }">
            <div v-if="readingBand" class="timeline-reading" :style="readingBand"></div>
            <div v-for="(height, index) in scaled" :key="index" class="timeline-bar"
                :class="{ active: activeBars.has(index), stacked: grouped }"
                :style="{ height: height + 'px', width: `calc(${barWidthPercent}% - 1px)` }"
                @pointerenter="onBarEnter(index)" @pointerleave="onBarLeave">
                <span v-for="segment in segmentsOf(index)" :key="segment.value" class="timeline-segment"
                    :style="{ height: segment.height + 'px', background: segment.color }"></span>
            </div>
        </div>

        <div v-if="minimapBars.length > 0" class="timeline-minimap"
            :title="zoomed ? 'The whole buffer: the box is the chart\'s view — click or drag to move it' : 'The whole buffer'"
            @pointerdown.stop="onMinimapDown" @pointermove.stop="onMinimapMove" @pointerup.stop="onMinimapUp"
            @pointercancel.stop="onMinimapUp" @click.stop>
            <div v-for="(height, index) in minimapBars" :key="index" class="timeline-minimap-bar"
                :style="{ height: height + 'px' }"></div>
            <div v-if="minimapRows" class="timeline-minimap-rows" :style="minimapRows"></div>
            <div v-if="minimapWindow" class="timeline-minimap-window" :style="minimapWindow"></div>
        </div>

        <div v-if="filterBox" class="timeline-filter" :style="{ left: filterBox.left + '%', width: filterBox.width + '%' }"></div>
        <div v-if="dragBox" class="timeline-drag" :style="{ left: dragBox.left + '%', width: dragBox.width + '%' }"></div>

        <button v-if="rowsOffView.before" class="timeline-rows-marker left" type="button"
            title="The rows on screen are older than the chart's view — click to show them" @pointerdown.stop
            @click="emit('rows')">‹ rows</button>
        <button v-if="rowsOffView.after" class="timeline-rows-marker right" type="button"
            title="The rows on screen are newer than the chart's view — click to show them" @pointerdown.stop
            @click="emit('rows')">rows ›</button>

        <template v-if="dragLabels">
            <div class="timeline-edge-label" :style="{ left: dragLabels.fromLeft + '%' }">{{ dragLabels.from }}</div>
            <div class="timeline-edge-label" :style="{ left: dragLabels.toLeft + '%' }">{{ dragLabels.to }}</div>
        </template>

        <div class="timeline-hover" v-if="hover" ref="tooltip" :class="hover.side"
            :style="{ left: hover.at + '%' }">
            <strong>{{ hover.count.toLocaleString() }}</strong> {{ hover.count === 1 ? "line" : "lines" }}
            <span class="timeline-hover-range">{{ hover.range }}</span>
            <div v-if="hover.series.length > 0" class="timeline-hover-series">
                <div v-for="entry in hover.series" :key="entry.value" class="timeline-hover-row">
                    <span class="timeline-swatch" :style="{ background: entry.color }"></span>
                    <span class="timeline-hover-value">{{ entry.value }}</span>
                    <span class="timeline-hover-count">{{ entry.count.toLocaleString() }}</span>
                </div>
            </div>
        </div>

        <div v-if="grouped && legendItems.length > 0" class="timeline-legend">
            <span v-for="item in legendItems" :key="item.value" class="timeline-legend-item">
                <span class="timeline-swatch" :style="{ background: item.color }"></span>{{ item.value }}
            </span>
            <span v-if="hiddenGroups > 0" class="timeline-legend-more">+{{ hiddenGroups }} more</span>
        </div>

        <div class="timeline-resize" tabindex="0" role="separator" aria-orientation="horizontal"
            aria-label="Resize the chart" :title="`Drag down for a taller chart (${chartHeight}px)`"
            @pointerdown.stop.prevent="onResizeStart" @keydown="onResizeKey"></div>

        <div class="timeline-controls">
            <Dropdown :model-value="String(bucketOverride)" :options="bucketOptions"
                title="How many bars the chart is divided into" @update:model-value="onBucketChoice" />
            <Dropdown :model-value="groupBy ?? ''" :options="groupOptions"
                title="Split the bars by one facet or by origin" @update:model-value="onGroupChoice" />
            <button v-if="zoomed" class="timeline-reset-zoom" @click="emit('resetzoom')"
                title="Reset the chart's zoom to the whole buffer">
                Reset zoom
            </button>
        </div>

        <div class="timeline-axis" v-if="ticks.length > 0">
            <span v-for="tick in ticks" :key="tick.ts" class="timeline-tick"
                :style="{ left: tickLeft(tick.fraction) }" :title="tickTitle(tick.ts)">
                {{ tick.label }}
            </span>
        </div>

        <div class="timeline-label" v-if="hasData && histogram"
            :title="filtered ? 'Records matching the query inside the timeframe; the bars show the time around it' : 'Records matching the query in the charted view'">
            <span v-if="zoomed" class="timeline-zoomed">zoomed · </span>{{ windowMatched.toLocaleString() }}
            {{ filtered ? "in window" : (zoomed ? "in view" : "matching") }}
            <span v-if="filtered && zoomed" class="timeline-view-count"> · {{ histogram.matched.toLocaleString() }} in view</span>
            <span v-if="histogram.truncated"> · last {{ histogram.scanned.toLocaleString() }} scanned</span>
        </div>
        <div class="timeline-label" v-else>No data in the buffer yet</div>
    </div>
</template>
