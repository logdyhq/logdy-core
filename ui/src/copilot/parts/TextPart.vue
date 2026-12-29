<script setup lang="ts">
import { computed } from "vue";
import { useAuiState } from "@assistant-ui/vue";
import { renderMarkdown } from "../format";

// Block markdown (paragraphs, lists, code, tables) rendered from text whose
// raw HTML is escaped: the model's reply never injects markup of its own.
const text = useAuiState((s) => (s.part.type === "text" ? s.part.text : ""));
const html = computed(() => renderMarkdown(text.value));
</script>

<template>
    <div class="cp-text cp-md" v-html="html"></div>
</template>
