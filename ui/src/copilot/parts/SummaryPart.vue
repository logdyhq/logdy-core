<script setup lang="ts">
import { ref } from "vue";

// The older conversation folded into one summary (automatic compaction): the
// card says how many messages it replaced, and the summary is one click away.
defineProps<{ text: string; replaced: number }>();
const open = ref(false);
</script>

<template>
    <div class="cp-summary" :class="{ open }">
        <button
            type="button"
            class="cp-summary-head"
            :aria-expanded="open"
            :title="open ? 'Hide the summary' : 'Show the summary'"
            @click="open = !open"
        >
            <span class="cp-summary-chev">▸</span>
            <span class="cp-summary-label">Context compacted</span>
            <span class="cp-summary-stat">{{ replaced }} message{{ replaced === 1 ? "" : "s" }} summarized</span>
        </button>
        <div v-if="open" class="cp-summary-body">{{ text }}</div>
    </div>
</template>
