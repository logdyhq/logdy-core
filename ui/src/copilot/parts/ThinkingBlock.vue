<script setup lang="ts">
import { ref, watch } from "vue";

// The model's reasoning (reasoning_content), streamed before the answer. It is
// open while it streams and folds away when the answer starts; the user can
// open it again.
const props = defineProps<{ text: string; done: boolean }>();
const open = ref(!props.done);
watch(
    () => props.done,
    (done) => {
        // open while it streams; fold it away when the answer (or the next tool
        // call) starts — the user can open it again
        open.value = !done;
    }
);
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
