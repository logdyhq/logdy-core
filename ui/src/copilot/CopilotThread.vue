<script setup lang="ts">
import { useAuiState, ThreadPrimitiveMessages, ThreadPrimitiveViewport } from "@assistant-ui/vue";
import CopilotMessage from "./CopilotMessage.vue";
import { sendMessage, copilotState } from "./state";

const empty = useAuiState((s) => s.thread.messages.length === 0);

const suggestions = [
    "What's failing in the last hour?",
    "Show the slowest requests",
    "Which sources are attached?",
    "Compare this hour with the previous one",
];
</script>

<template>
    <ThreadPrimitiveViewport class="cp-thread" :auto-scroll="true">
        <div v-if="!empty" class="cp-thread-inner">
            <ThreadPrimitiveMessages>
                <CopilotMessage />
            </ThreadPrimitiveMessages>
            <div
                v-if="copilotState.running && copilotState.waiting"
                class="cp-msg cp-msg-assistant cp-wait"
                role="status"
                aria-label="Waiting for the model"
            >
                <span class="cp-avatar" aria-hidden="true">✦</span>
                <div class="cp-msg-body">
                    <span class="cp-dots"><i></i><i></i><i></i></span>
                </div>
            </div>
        </div>
        <div v-else class="cp-empty">
            <div class="cp-empty-icon">✦</div>
            <div class="cp-empty-title">Ask about your logs</div>
            <div class="cp-empty-text">
                The copilot reads the same API the table uses. It can filter the view, open a record and attach sources.
            </div>
            <div class="cp-chips">
                <button
                    v-for="suggestion in suggestions"
                    :key="suggestion"
                    class="cp-chip"
                    :disabled="!copilotState.instance"
                    @click="sendMessage(suggestion)"
                >
                    {{ suggestion }}
                </button>
            </div>
        </div>
    </ThreadPrimitiveViewport>
</template>
