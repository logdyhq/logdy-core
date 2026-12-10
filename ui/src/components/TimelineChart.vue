<script setup lang="ts">
import { computed, ref } from "vue"
import type { Histogram } from "../data"
import { barHeights, bucketLabel, dragToRange, tsToFraction } from "../timeline"

const props = defineProps<{
    histogram: Histogram | null
    /** Current timeframe, in seconds (0 = open ended). */
    from: number
    to: number
}>()

const emit = defineEmits<{
    (e: "range", range: { from: number, to: number }): void
}>()

const HEIGHT = 44

const root = ref<HTMLElement>()

// a drag in progress, as fractions of the chart width
const dragStart = ref<number | null>(null)
const dragEnd = ref<number | null>(null)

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

/** The committed timeframe drawn as a band, so the current selection is visible. */
const selectionBand = computed(() => {
    const histogram = props.histogram

    // "no timeframe" is not a selection of the whole range: draw nothing
    if (!histogram || !hasData.value || (props.from <= 0 && props.to <= 0)) {
        return null
    }

    const first = histogram.firstTs
    const last = histogram.lastTs

    const start = props.from > 0 ? props.from * 1000 : first
    const end = props.to > 0 ? props.to * 1000 : last

    const left = tsToFraction(start, first, last) * 100
    const right = tsToFraction(end, first, last) * 100

    return { left: Math.min(left, right), width: Math.max(0.5, Math.abs(right - left)) }
})

/** The band being dragged, before it is applied. */
const dragBand = computed(() => {
    if (dragStart.value === null || dragEnd.value === null) {
        return null
    }

    const left = Math.min(dragStart.value, dragEnd.value) * 100
    const width = Math.abs(dragEnd.value - dragStart.value) * 100

    return { left, width }
})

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

    dragStart.value = fractionFor(event)
    dragEnd.value = dragStart.value
    root.value?.setPointerCapture(event.pointerId)
}

const onPointerMove = (event: PointerEvent) => {
    if (dragStart.value === null) {
        return
    }

    dragEnd.value = fractionFor(event)
}

const onPointerUp = () => {
    const histogram = props.histogram
    if (dragStart.value === null || dragEnd.value === null || !histogram) {
        return
    }

    const start = dragStart.value
    const end = dragEnd.value

    dragStart.value = null
    dragEnd.value = null

    // a click is not a range: it would select a sliver nobody asked for
    if (Math.abs(end - start) < 0.005) {
        return
    }

    emit("range", dragToRange(start, end, histogram.firstTs, histogram.lastTs))
}

const titleFor = (index: number): string => {
    const histogram = props.histogram
    if (!histogram) {
        return ""
    }

    const count = histogram.counts[index] ?? 0

    return `${bucketLabel(index, histogram.firstTs, histogram.bucketMs)} · ${count} ${count === 1 ? "line" : "lines"}`
}
</script>

<template>
    <div class="timeline" ref="root" :class="{ dragging: dragStart !== null, empty: !hasData }" @pointerdown="onPointerDown"
        @pointermove="onPointerMove" @pointerup="onPointerUp" @pointercancel="onPointerUp"
        :title="hasData ? 'Drag across the chart to filter by time' : ''">
        <div class="timeline-bars" v-if="hasData">
            <div v-for="(height, index) in scaled" :key="index" class="timeline-bar"
                :style="{ height: height + 'px', width: `calc(${barWidthPercent}% - 1px)` }" :title="titleFor(index)">
            </div>
        </div>

        <div v-if="selectionBand" class="timeline-selection"
            :style="{ left: selectionBand.left + '%', width: selectionBand.width + '%' }"></div>

        <div v-if="dragBand" class="timeline-drag"
            :style="{ left: dragBand.left + '%', width: dragBand.width + '%' }"></div>

        <div class="timeline-label" v-if="hasData && histogram">
            {{ histogram.matched.toLocaleString() }} matching
            <span v-if="histogram.truncated"> · last {{ histogram.scanned.toLocaleString() }} scanned</span>
        </div>
        <div class="timeline-label" v-else>No data in the buffer yet</div>
    </div>
</template>
