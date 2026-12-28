<script setup lang="ts">
import { computed } from "vue";
import { useAuiState } from "@assistant-ui/vue";
import { argsPreview } from "../format";

// One tool call: what ran, with what arguments, what came back.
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
</script>

<template>
    <div class="cp-tool" :class="'cp-tool-' + status">
        <span class="cp-tool-chev">▸</span>
        <span class="cp-tool-name">{{ name }}</span>
        <span class="cp-tool-args" :title="args">{{ args }}</span>
        <span class="cp-tool-stat">{{ stat }}</span>
    </div>
</template>
