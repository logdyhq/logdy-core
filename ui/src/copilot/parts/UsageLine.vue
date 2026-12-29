<script setup lang="ts">
import { computed } from "vue";
import { tokensLabel } from "../format";

// What a turn cost: the tokens the model read (input, with the cached share of
// the prompt), the tokens it wrote, and how much of the instance's context
// window the latest call took.
const props = defineProps<{ input: number; output: number; cached: number; context: number; window: number }>();

const pct = computed(() => {
    if (!props.window || props.window <= 0) return 0;
    return Math.min(100, Math.max(0, Math.round((props.context / props.window) * 100)));
});
const inputTitle = computed(() => `${props.input.toLocaleString()} input tokens (the prompt)`);
const outputTitle = computed(() => `${props.output.toLocaleString()} output tokens (the answer)`);
const cachedTitle = computed(() => `${props.cached.toLocaleString()} tokens of the prompt served from the provider's prompt cache`);
const contextTitle = computed(
    () => `The latest request took ${props.context.toLocaleString()} of the ${props.window.toLocaleString()}-token context window (${pct.value}%)`
);
</script>

<template>
    <div class="cp-usage">
        <span class="cp-usage-item" :title="inputTitle">↑ {{ tokensLabel(input) }} in</span>
        <span class="cp-usage-sep">·</span>
        <span class="cp-usage-item" :title="outputTitle">↓ {{ tokensLabel(output) }} out</span>
        <span class="cp-usage-sep">·</span>
        <span class="cp-usage-item" :title="cachedTitle">{{ tokensLabel(cached) }} cached</span>
        <span class="cp-usage-sep">·</span>
        <span class="cp-usage-ctx" :title="contextTitle">
            <span class="cp-usage-meter" :aria-label="contextTitle"><i :style="{ width: pct + '%' }"></i></span>
            context {{ tokensLabel(context) }} / {{ tokensLabel(window) }} ({{ pct }}%)
        </span>
    </div>
</template>
