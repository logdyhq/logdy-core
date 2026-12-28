<script setup lang="ts">
import { computed, onMounted } from "vue";
import { AuiProvider } from "@assistant-ui/vue";
import { useMainStore } from "../store";
import { copilotAuiConfig } from "./runtime";
import { copilotState, initCopilot } from "./state";
import CopilotHeader from "./CopilotHeader.vue";
import CopilotThread from "./CopilotThread.vue";
import CopilotComposer from "./CopilotComposer.vue";
import CopilotFull from "./CopilotFull.vue";
import "./copilot.css";

const store = useMainStore();

onMounted(() => initCopilot());

// The row drawer owns the right side: while a record is open the rail keeps
// only a strip with the conversation waiting behind it.
const strip = computed(() => Boolean(store.drawer.row) && !copilotState.full);

const openFromStrip = () => {
    store.closeLogDrawer();
};
</script>

<template>
    <AuiProvider :config="copilotAuiConfig">
        <aside v-if="copilotState.open && !copilotState.full" class="cp-rail" :class="{ 'cp-rail-strip': strip }">
            <template v-if="strip">
                <button class="cp-sbtn" title="Open the copilot" @click="openFromStrip">✦</button>
            </template>
            <template v-else>
                <CopilotHeader />
                <CopilotThread />
                <CopilotComposer />
            </template>
        </aside>
        <CopilotFull v-if="copilotState.full" />
    </AuiProvider>
</template>
