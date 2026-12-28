<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import { AuiProvider } from "@assistant-ui/vue";
import { useMainStore } from "../store";
import { copilotAuiConfig } from "./runtime";
import {
    RAIL_WIDTH_MAX,
    RAIL_WIDTH_MIN,
    clampCopilotRailWidth,
    commitRailWidth,
    copilotState,
    initCopilot,
    previewRailWidth,
    setRailWidth,
} from "./state";
import CopilotHeader from "./CopilotHeader.vue";
import CopilotThread from "./CopilotThread.vue";
import CopilotComposer from "./CopilotComposer.vue";
import CopilotFull from "./CopilotFull.vue";
import "./copilot.css";

const store = useMainStore();

const windowWidth = ref(typeof window === "undefined" ? 1440 : window.innerWidth);
const onWindowResize = () => {
    windowWidth.value = window.innerWidth;
};

onMounted(() => {
    initCopilot();
    window.addEventListener("resize", onWindowResize);
});
onBeforeUnmount(() => {
    window.removeEventListener("resize", onWindowResize);
    stopDragging();
});

// The row drawer owns the right side: while a record is open the rail keeps
// only a strip with the conversation waiting behind it.
const strip = computed(() => Boolean(store.drawer.row) && !copilotState.full);

const openFromStrip = () => {
    store.closeLogDrawer();
};

// The rail may not swallow the table: its upper bound also leaves the table
// and the left column room on a narrower window.
const railMax = computed(() => {
    const room = Math.max(RAIL_WIDTH_MIN, windowWidth.value - 480);
    return Math.min(RAIL_WIDTH_MAX, room);
});
const railWidth = computed(() => clampCopilotRailWidth(copilotState.railWidth, railMax.value));
const railStyle = computed(() =>
    strip.value ? undefined : { width: `${railWidth.value}px`, flexBasis: `${railWidth.value}px` }
);

let drag: { pointerId: number; startX: number; startWidth: number } | null = null;

const onDragMove = (event: PointerEvent) => {
    if (!drag || event.pointerId !== drag.pointerId) {
        return;
    }
    // the handle is the rail's left edge: dragging left gives the rail more room
    previewRailWidth(drag.startWidth + (drag.startX - event.clientX), railMax.value);
};

const stopDragging = () => {
    if (!drag) {
        return;
    }
    drag = null;
    window.removeEventListener("pointermove", onDragMove);
    window.removeEventListener("pointerup", onDragEnd);
    window.removeEventListener("pointercancel", onDragEnd);
    document.body.style.cursor = "";
    document.body.style.userSelect = "";
};

const onDragEnd = (event: PointerEvent) => {
    if (!drag || event.pointerId !== drag.pointerId) {
        return;
    }
    stopDragging();
    commitRailWidth();
};

const startDragging = (event: PointerEvent) => {
    if (event.button !== 0 || drag) {
        return;
    }
    event.preventDefault();
    drag = { pointerId: event.pointerId, startX: event.clientX, startWidth: railWidth.value };
    window.addEventListener("pointermove", onDragMove);
    window.addEventListener("pointerup", onDragEnd);
    window.addEventListener("pointercancel", onDragEnd);
    document.body.style.cursor = "col-resize";
    document.body.style.userSelect = "none";
};

const nudge = (direction: number) => {
    setRailWidth(railWidth.value + direction * 16, railMax.value);
};

const onResizeKey = (event: KeyboardEvent) => {
    if (event.key === "ArrowLeft") {
        event.preventDefault();
        nudge(1);
    } else if (event.key === "ArrowRight") {
        event.preventDefault();
        nudge(-1);
    }
};
</script>

<template>
    <AuiProvider :config="copilotAuiConfig">
        <aside
            v-if="copilotState.open && !copilotState.full"
            class="cp-rail"
            :class="{ 'cp-rail-strip': strip }"
            :style="railStyle"
        >
            <template v-if="strip">
                <button class="cp-sbtn" title="Open the copilot" @click="openFromStrip">✦</button>
            </template>
            <template v-else>
                <CopilotHeader />
                <CopilotThread />
                <CopilotComposer />
                <div
                    class="cp-resize"
                    role="separator"
                    aria-orientation="vertical"
                    aria-label="Resize the copilot (drag, or arrow keys)"
                    :aria-valuenow="railWidth"
                    :aria-valuemin="RAIL_WIDTH_MIN"
                    :aria-valuemax="railMax"
                    tabindex="0"
                    title="Drag to resize · arrow keys while focused"
                    @pointerdown="startDragging"
                    @keydown="onResizeKey"
                ></div>
            </template>
        </aside>
        <CopilotFull v-if="copilotState.full" />
    </AuiProvider>
</template>
