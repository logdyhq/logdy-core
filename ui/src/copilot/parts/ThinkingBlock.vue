<script setup lang="ts">
import { ref } from "vue";

// The model's reasoning (reasoning_content), streamed before the answer. It is
// collapsed by default — the header ("Thinking…" while it streams, "Thought"
// after) is the cue; click to read it.
defineProps<{ text: string; done: boolean }>();
const open = ref(false);
</script>

<template>
    <div class="cp-think" :class="{ done, open }">
        <button
            type="button"
            class="cp-think-head"
            :aria-expanded="open"
            :title="open ? 'Hide the reasoning' : 'Show the reasoning'"
            @click="open = !open"
        >
            <span class="cp-think-chev">▸</span>
            <span class="cp-think-label">{{ done ? "Thought" : "Thinking…" }}</span>
        </button>
        <div v-if="open" class="cp-think-body">{{ text }}</div>
    </div>
</template>
