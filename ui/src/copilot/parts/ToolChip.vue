<script setup lang="ts">
import { computed, ref } from "vue";
import { useAuiState } from "@assistant-ui/vue";
import { argsPreview, prettyValue } from "../format";

// One tool call: what ran, with what arguments, what came back. The row is the
// summary; clicking it opens the call's arguments and the tool's response.
const part = useAuiState((s) => (s.part.type === "tool-call" ? s.part : null));
const name = computed(() => part.value?.toolName ?? "tool");
const args = computed(() => argsPreview(part.value?.args ?? {}, 160));

const artifact = computed(() => (part.value?.artifact ?? {}) as { status?: string; summary?: string; isError?: boolean });
const status = computed(() => artifact.value.status ?? (part.value?.result !== undefined ? "ok" : "running"));
const stat = computed(() => {
    switch (status.value) {
        case "running":
            return "running…";
        case "waiting":
            return "waiting for you";
        case "denied":
            return artifact.value.summary || "declined";
        case "blocked":
            return artifact.value.summary || "read-only";
        default:
            return artifact.value.summary || (artifact.value.isError || part.value?.isError ? "failed" : "ok");
    }
});

const open = ref(false);
const argsFull = computed(() => prettyValue(part.value?.args ?? {}));
const response = computed(() => {
    const result = part.value?.result;
    if (result === undefined || result === null) {
        if (status.value === "running") return "Still running — no response yet.";
        if (status.value === "waiting") return "Not run yet — waiting for your confirmation.";
        return "No response was recorded for this call.";
    }
    return prettyValue(result);
});
</script>

<template>
    <div class="cp-tool" :class="['cp-tool-' + status, { 'cp-tool-open': open }]">
        <button
            type="button"
            class="cp-tool-head"
            :aria-expanded="open"
            :title="open ? 'Hide the arguments and the response' : 'Show the arguments and the response'"
            @click="open = !open"
        >
            <span class="cp-tool-chev">▸</span>
            <span class="cp-tool-name">{{ name }}</span>
            <span class="cp-tool-args">{{ args }}</span>
            <span class="cp-tool-stat">{{ stat }}</span>
        </button>
        <div v-if="open" class="cp-tool-body">
            <div class="cp-tool-label">Arguments</div>
            <pre class="cp-tool-pre">{{ argsFull }}</pre>
            <div class="cp-tool-label">Response</div>
            <pre class="cp-tool-pre">{{ response }}</pre>
        </div>
    </div>
</template>
