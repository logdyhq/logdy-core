<script setup lang="ts">
import { computed } from "vue";
import { useAuiState } from "@assistant-ui/vue";
import { renderInlineMarkdown } from "../format";

// Inline markdown over escaped text: the model's reply never injects markup.
const text = useAuiState((s) => (s.part.type === "text" ? s.part.text : ""));
const html = computed(() => renderInlineMarkdown(text.value));
</script>

<template>
    <p class="cp-text" v-html="html"></p>
</template>
