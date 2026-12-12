<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue"
import type { Histogram } from "../data"
import {
    DragState,
    TimelineSelection,
    barHeights,
    bucketCountInRange,
    chartBarHeight,
    dragUpdate,
    formatBucketRange,
    formatTimelineEdge,
    groupColor,
    stackSegments,
    axisTicks,
    fractionToTs,
    hitTestSelection,
    selectionToRange,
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
    /** True while the chart data is being computed on the backend. */
    loading?: boolean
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
}>()

const emit = defineEmits<{
    // Every change of the window is also a zoom decision: the chart re-centres
    // around it, so panning loads the neighbouring time and dragging an edge
    // outward zooms out.
    (e: "range", range: { from: number, to: number }): void
    /** Step the window out one level, keeping the timeframe. */
    (e: "zoomout"): void
    /** Forget the zoom and the timeframe entirely: the whole buffer again. */
    (e: "resetzoom"): void
    /** A bucket was clicked: put the viewport at that time (ms). */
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
 * Records matching the query inside the selection.
 *
 * The bars cover the selection plus the context around it, so their total is not
 * the window's count: the sidebar facets describe the window, and the chart has to
 * agree with them or the two numbers look like a contradiction.
 */
const windowMatched = computed(() => {
    const histogram = props.histogram
    const current = selection.value

    if (!histogram) {
        return 0
    }
    if (!current) {
        return histogram.matched
    }

    // the facet read is exact; the buckets are the fallback while it is in flight
    if (props.windowCount > 0) {
        return props.windowCount
    }

    const span = histogram.lastTs - histogram.firstTs
    const from = histogram.firstTs + current.from * span
    const to = histogram.firstTs + current.to * span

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

/** The current timeframe as fractions of the chart, or null when unset. */
const selection = computed<TimelineSelection | null>(() => {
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

const band = computed(() => {
    const current = preview.value ?? selection.value
    if (!current) {
        return null
    }

    return {
        left: Math.min(current.from, current.to) * 100,
        width: Math.max(0.4, Math.abs(current.to - current.from) * 100),
    }
})

// a drag in progress
const drag = ref<DragState | null>(null)
const dragging = computed(() => drag.value !== null)

// Pointer capture is taken only once the pointer really moves: capturing on
// pointerdown would retarget the click and the bar's click would be lost.
const capture = ref<{ id: number, x: number, taken: boolean } | null>(null)
const preview = ref<TimelineSelection | null>(null)

const fractionFor = (event: PointerEvent): number => {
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
    const hit = hitTestSelection(fraction, selection.value, root.value?.getBoundingClientRect().width ?? 0)

    if (hit === "resize-left" || hit === "resize-right") {
        drag.value = { mode: hit, anchor: fraction, initial: { ...selection.value! } }
    } else {
        // Everything else draws: the window body is pointer-transparent, so this
        // also covers starting a new region inside the current one.
        drag.value = { mode: "create", anchor: fraction, initial: { from: fraction, to: fraction } }
    }

    preview.value = drag.value.initial
    capture.value = { id: event.pointerId, x: event.clientX, taken: false }
}

/** Starts a move from the horizontal grip in the middle of the window. */
const startMove = (event: PointerEvent) => {
    if (!selection.value || !hasData.value) {
        return
    }

    event.stopPropagation()

    drag.value = {
        mode: "move",
        anchor: fractionFor(event),
        initial: { ...selection.value },
    }
    preview.value = drag.value.initial
    root.value?.setPointerCapture(event.pointerId)
}

const onPointerMove = (event: PointerEvent) => {
    if (!drag.value) {
        return
    }

    if (capture.value && !capture.value.taken && Math.abs(event.clientX - capture.value.x) > 4) {
        root.value?.setPointerCapture(capture.value.id)
        capture.value.taken = true
    }

    preview.value = dragUpdate(drag.value, fractionFor(event))
}

const onPointerUp = (event: PointerEvent) => {
    const histogram = props.histogram
    const state = drag.value
    const result = preview.value

    const pointerCapture = capture.value
    drag.value = null
    preview.value = null
    capture.value = null

    if (pointerCapture?.taken) {
        try {
            root.value?.releasePointerCapture(pointerCapture.id)
        } catch {
            // the pointer is already gone; nothing to release
        }
    }

    if (!histogram || !state || !result) {
        return
    }

    if (state.mode === "create" && Math.abs(result.to - result.from) < 0.005) {
        // A press without a drag is a click, not a sliver selection: move the
        // viewport to the time under the pointer.
        const fraction = fractionFor(event)
        const span = histogram.lastTs - histogram.firstTs

        emit("bar", Math.round(histogram.firstTs + fraction * span))

        return
    }

    emit("range", selectionToRange(result, histogram.firstTs, histogram.lastTs))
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
// picker, and a selection without dates is guesswork.
const dragLabels = computed(() => {
    const histogram = props.histogram
    const current = preview.value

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

// Hovering a bar explains it: how many lines it holds and which time range it is.
const hover = ref<{
    index: number
    count: number
    range: string
    left: number
    series: { value: string, count: number, color: string }[]
} | null>(null)

const onBarEnter = (index: number) => {
    const histogram = props.histogram
    if (!histogram) {
        return
    }

    const center = ((index + 0.5) / histogram.counts.length) * 100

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
        // keep the tooltip inside the chart at both ends
        left: Math.min(92, Math.max(8, center)),
    }
}

const onBarLeave = () => {
    hover.value = null
}

// The chart's height is a drag on its bottom edge. The selection's grip sits on
// that same edge but on top of it, so moving the window keeps winning there.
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
 */
const readingBand = computed(() => {
    const histogram = props.histogram
    const visible = props.visible
    if (!histogram || !visible || !previewing.value || histogram.lastTs <= histogram.firstTs) {
        return null
    }

    const span = histogram.lastTs - histogram.firstTs
    const from = Math.min(1, Math.max(0, (visible.from - histogram.firstTs) / span))
    const to = Math.min(1, Math.max(0, (visible.to - histogram.firstTs) / span))

    return {
        left: `${(from * 100).toFixed(3)}%`,
        width: `${(Math.max(0.002, to - from) * 100).toFixed(3)}%`,
    }
})

const onGroupChoice = (value: string) => {
    emit("group", value.length > 0 ? value : null)
}
</script>

<template>
    <div class="timeline" ref="root" :class="{ dragging: drag !== null, empty: !hasData }"
        :style="{ height: chartHeight + 'px' }" :data-height="chartHeight"
        :data-from-ts="histogram?.firstTs ?? 0" :data-to-ts="histogram?.lastTs ?? 0" @pointerdown="onPointerDown"
        @pointermove="onPointerMove" @pointerup="onPointerUp" @pointercancel="onPointerUp">
        <div class="panel-progress" v-if="loading"></div>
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

        <div v-if="band" class="timeline-selection" :class="{ moving: drag?.mode === 'move' }"
            :style="{ left: band.left + '%', width: band.width + '%' }">
            <span class="timeline-handle left" :class="{ active: drag?.mode === 'resize-left' }"></span>
            <span class="timeline-handle right" :class="{ active: drag?.mode === 'resize-right' }"></span>
            <span v-if="!dragging" class="timeline-grip" title="Drag to move the window"
                @pointerdown="startMove"></span>
        </div>

        <template v-if="dragLabels">
            <div class="timeline-edge-label" :style="{ left: dragLabels.fromLeft + '%' }">{{ dragLabels.from }}</div>
            <div class="timeline-edge-label" :style="{ left: dragLabels.toLeft + '%' }">{{ dragLabels.to }}</div>
        </template>

        <div class="timeline-hover" v-if="hover"
            :style="{ left: hover.left + '%' }">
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
            <button v-if="zoomed" class="timeline-zoom-out" @click="emit('zoomout')"
                title="Zoom the chart out one level, keeping the time filter">
                ⟲
            </button>
            <button v-if="zoomed" class="timeline-reset-zoom" @click="emit('resetzoom')"
                title="Reset the view and the time filter to the whole buffer">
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
            :title="selection ? 'Records matching the query inside the selected window; the bars also show the time around it' : 'Records matching the query in the buffer'">
            <span v-if="zoomed" class="timeline-zoomed">zoomed · </span>{{ windowMatched.toLocaleString() }}
            {{ selection ? "in window" : "matching" }}
            <span v-if="selection" class="timeline-view-count"> · {{ histogram.matched.toLocaleString() }} in view</span>
            <span v-if="histogram.truncated"> · last {{ histogram.scanned.toLocaleString() }} scanned</span>
        </div>
        <div class="timeline-label" v-else>No data in the buffer yet</div>
    </div>
</template>
