<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue"
import type { Histogram } from "../data"
import {
    DragState,
    TimelineSelection,
    barHeights,
    dragUpdate,
    formatBucketRange,
    formatTimelineEdge,
    axisTicks,
    fractionToTs,
    hitTestSelection,
    selectionToRange,
    tsToFraction,
} from "../timeline"

const props = defineProps<{
    histogram: Histogram | null
    /** The pinned bar count, 0 for automatic. */
    bucketOverride: number
    /** True when the chart is drawing a zoomed window, not the whole buffer. */
    zoomed: boolean
    /** The time span the rows on screen cover, in milliseconds. */
    loaded: { from: number, to: number } | null
    /** How many rows are on screen. */
    loadedCount: number
    /** Where the page was placed in the window (ms); null means "at the newest". */
    cursor: number | null
    /** Current timeframe, in seconds (0 = open ended). */
    from: number
    to: number
}>()

const emit = defineEmits<{
    // Every change of the window is also a zoom decision: the chart re-centres
    // around it, so panning loads the neighbouring time and dragging an edge
    // outward zooms out.
    (e: "range", range: { from: number, to: number }): void
    (e: "zoomout"): void
    /** The new upper bound of the page, in milliseconds (null: back to newest). */
    (e: "window", cursorMs: number | null): void
    /** The chart width, so the parent can ask for as many bars as fit. */
    (e: "width", width: number): void
    /** An explicit bar count; 0 means "as many as fit". */
    (e: "buckets", buckets: number): void
}>()

const BUCKET_CHOICES = [0, 30, 60, 120, 250]
const HEIGHT = 44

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

const onBucketChoice = (event: Event) => {
    emit("buckets", Number((event.target as HTMLSelectElement).value))
}

const scaled = computed(() => barHeights(props.histogram?.counts ?? [], HEIGHT))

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
    root.value?.setPointerCapture(event.pointerId)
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
    if (stripDrag.value) {
        onStripMove(event)

        return
    }

    if (!drag.value) {
        return
    }

    preview.value = dragUpdate(drag.value, fractionFor(event))
}

const onPointerUp = () => {
    if (stripDrag.value) {
        endStripDrag()

        return
    }

    const histogram = props.histogram
    const state = drag.value
    const result = preview.value

    drag.value = null
    preview.value = null

    if (!histogram || !state || !result) {
        return
    }

    // a click is not a range: it would select a sliver nobody asked for
    if (state.mode === "create" && Math.abs(result.to - result.from) < 0.005) {
        return
    }

    emit("range", selectionToRange(result, histogram.firstTs, histogram.lastTs))
}

/**
 * How many records the selection holds, from the chart's own buckets.
 *
 * The strip is a scrollbar thumb: its width is the share of the window the page
 * holds, not the span of time its rows happen to carry. Row timestamps do not have
 * to follow the order the rows were read in (a replayed feed is backdated), so a
 * time span would sometimes cover the whole window while only 200 of 2,000 rows
 * are on screen.
 */
const selectionRecords = computed(() => {
    const histogram = props.histogram
    const current = selection.value

    if (!histogram || !current) {
        return 0
    }

    const span = histogram.lastTs - histogram.firstTs
    const from = histogram.firstTs + current.from * span
    const to = histogram.firstTs + current.to * span

    let total = 0
    histogram.counts.forEach((count, index) => {
        const centre = histogram.firstTs + (index + 0.5) * histogram.bucketMs
        if (centre >= from && centre <= to) {
            total += count
        }
    })

    return total
})

/**
 * Where the loaded page sits inside the selected timeframe.
 *
 * The selection is the question ("these 18 days"), the strip is the answer the
 * table is showing right now ("200 of 2,000 records, here"). When the page holds
 * the whole window there is nothing to slide and the strip is hidden.
 */
const loadedBand = computed(() => {
    const histogram = props.histogram
    const current = selection.value
    const loaded = props.loaded

    if (!histogram || !current || !loaded || props.loadedCount <= 0) {
        return null
    }

    const total = selectionRecords.value
    if (total <= props.loadedCount) {
        return null
    }

    const selectionWidth = current.to - current.from
    const share = Math.min(1, props.loadedCount / total)

    // The thumb marks where the user put the window, not where the rows happen to
    // end: dragging it must leave it under the pointer while the table reloads.
    const anchor = props.cursor !== null && props.cursor > 0 ? props.cursor : loaded.to
    const right = tsToFraction(Math.min(anchor, histogram.lastTs), histogram.firstTs, histogram.lastTs)

    if (!Number.isFinite(right) || right <= current.from) {
        return null
    }

    const left = Math.max(current.from, right - selectionWidth * share)

    return { left: left * 100, width: Math.max(0.4, (Math.min(right, current.to) - left) * 100) }
})

const stripHover = ref(false)
const stripLabel = computed(() => {
    if (!loadedBand.value || !props.histogram) {
        return null
    }

    const total = selectionRecords.value
    const share = total > 0 ? Math.round((props.loadedCount / total) * 100) : 0

    return {
        left: loadedBand.value.left + loadedBand.value.width / 2,
        text: `currently in viewport · ${props.loadedCount.toLocaleString()} of ~${total.toLocaleString()} (${share}%)`,
    }
})

// dragging the strip slides the page through the timeframe
const stripDrag = ref<{ anchor: number, span: number } | null>(null)
const stripPreview = ref<number | null>(null)

const stripBand = computed(() => {
    if (!loadedBand.value) {
        return null
    }

    const offset = stripPreview.value ?? 0

    return {
        left: Math.min(100 - loadedBand.value.width, Math.max(0, loadedBand.value.left + offset)),
        width: loadedBand.value.width,
    }
})

const startStripDrag = (event: PointerEvent) => {
    if (!loadedBand.value) {
        return
    }

    event.stopPropagation()

    const fraction = fractionFor(event)
    stripDrag.value = { anchor: fraction, span: (loadedBand.value.width / 100) }
    stripPreview.value = 0
    root.value?.setPointerCapture(event.pointerId)
}

const onStripMove = (event: PointerEvent) => {
    if (!stripDrag.value) {
        return
    }

    const histogram = props.histogram
    if (!histogram) {
        return
    }

    const delta = fractionFor(event) - stripDrag.value.anchor
    const width = histogram.lastTs - histogram.firstTs
    const current = loadedBand.value

    if (!current) {
        return
    }

    // keep the strip inside the chart while dragging
    const offset = (delta * width / (width || 1)) * 100
    const clamped = Math.min(100 - current.width - current.left, Math.max(-current.left, offset))
    stripPreview.value = clamped
}

const endStripDrag = () => {
    const histogram = props.histogram
    const span = stripDrag.value
    const preview = stripPreview.value
    const band = loadedBand.value

    stripDrag.value = null
    stripPreview.value = null

    if (!histogram || !span || preview === null || !band) {
        return
    }

    if (Math.abs(preview) < 0.2) {
        return
    }

    // the strip moved by `preview` percent: its new right edge is the page cursor
    const movedRight = (band.left + preview + band.width) / 100
    const cursor = fractionToTs(movedRight, histogram.firstTs, histogram.lastTs)

    emit("window", Math.round(cursor))
}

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

// Hovering a bar explains it: how many lines it holds and which time range it is.
const hover = ref<{ index: number, count: number, range: string, left: number } | null>(null)

const onBarEnter = (index: number) => {
    const histogram = props.histogram
    if (!histogram) {
        return
    }

    const center = ((index + 0.5) / histogram.counts.length) * 100

    hover.value = {
        index,
        count: histogram.counts[index] ?? 0,
        range: formatBucketRange(index, histogram.firstTs, histogram.bucketMs),
        // keep the tooltip inside the chart at both ends
        left: Math.min(92, Math.max(8, center)),
    }
}

const onBarLeave = () => {
    hover.value = null
}
</script>

<template>
    <div class="timeline" ref="root" :class="{ dragging: drag !== null, empty: !hasData }"
        :data-from-ts="histogram?.firstTs ?? 0" :data-to-ts="histogram?.lastTs ?? 0" @pointerdown="onPointerDown"
        @pointermove="onPointerMove" @pointerup="onPointerUp" @pointercancel="onPointerUp">
        <div class="timeline-bars" v-if="hasData">
            <div v-for="(height, index) in scaled" :key="index" class="timeline-bar"
                :style="{ height: height + 'px', width: `calc(${barWidthPercent}% - 1px)` }"
                @pointerenter="onBarEnter(index)" @pointerleave="onBarLeave">
            </div>
        </div>

        <div v-if="band" class="timeline-selection" :class="{ moving: drag?.mode === 'move' }"
            :style="{ left: band.left + '%', width: band.width + '%' }">
            <span class="timeline-handle left" :class="{ active: drag?.mode === 'resize-left' }"></span>
            <span class="timeline-handle right" :class="{ active: drag?.mode === 'resize-right' }"></span>
            <span v-if="!dragging" class="timeline-grip" title="Drag to move the window"
                @pointerdown="startMove"></span>
        </div>

        <div v-if="stripBand" class="timeline-loaded" :class="{ dragging: stripDrag !== null }"
            :style="{ left: stripBand.left + '%', width: stripBand.width + '%' }"
            title="Drag to move the viewport through the window"
            @pointerdown="startStripDrag" @pointerenter="stripHover = true" @pointerleave="stripHover = false"></div>

        <div v-if="stripLabel && (stripHover || stripDrag !== null)" class="timeline-loaded-label"
            :style="{ left: Math.min(92, Math.max(8, stripLabel.left)) + '%' }">
            {{ stripLabel.text }}
        </div>

        <template v-if="dragLabels">
            <div class="timeline-edge-label" :style="{ left: dragLabels.fromLeft + '%' }">{{ dragLabels.from }}</div>
            <div class="timeline-edge-label" :style="{ left: dragLabels.toLeft + '%' }">{{ dragLabels.to }}</div>
        </template>

        <div class="timeline-hover" v-if="hover"
            :style="{ left: hover.left + '%' }">
            <strong>{{ hover.count.toLocaleString() }}</strong> {{ hover.count === 1 ? "line" : "lines" }}
            <span class="timeline-hover-range">{{ hover.range }}</span>
        </div>

        <div class="timeline-controls">
            <select class="timeline-buckets" :value="bucketOverride" @change="onBucketChoice"
                title="How many bars the chart is divided into">
                <option v-for="choice in BUCKET_CHOICES" :key="choice" :value="choice">
                    {{ choice === 0 ? "auto bars" : choice + " bars" }}
                </option>
            </select>
            <button v-if="zoomed" class="timeline-zoom-out" @click="emit('zoomout')"
                title="Zoom the chart back out one level">
                ⟲ zoom out
            </button>
        </div>

        <div class="timeline-axis" v-if="ticks.length > 0">
            <span v-for="tick in ticks" :key="tick.ts" class="timeline-tick"
                :style="{ left: tickLeft(tick.fraction) }" :title="tickTitle(tick.ts)">
                {{ tick.label }}
            </span>
        </div>

        <div class="timeline-label" v-if="hasData && histogram">
            <span v-if="zoomed" class="timeline-zoomed">zoomed · </span>{{ histogram.matched.toLocaleString() }} matching
            <span v-if="histogram.truncated"> · last {{ histogram.scanned.toLocaleString() }} scanned</span>
        </div>
        <div class="timeline-label" v-else>No data in the buffer yet</div>
    </div>
</template>
