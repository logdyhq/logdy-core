<script setup lang="ts">
import { computed } from "vue";
import { describeView } from "../view";
import { undoView } from "../state";
import type { CopilotViewArgs } from "../types";

const props = defineProps<{ props: CopilotViewArgs; undone: boolean; callId: string }>();
const label = computed(() => describeView(props.props ?? {}));
</script>

<template>
    <div class="cp-viewchip" :class="{ undone }">
        <span class="cp-vic" aria-hidden="true">✓</span>
        <span class="cp-vtxt">{{ undone ? "Undone · " : "" }}{{ label }}</span>
        <button v-if="!undone" class="cp-undo" @click="undoView(callId)">Undo</button>
    </div>
</template>
