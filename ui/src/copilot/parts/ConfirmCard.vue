<script setup lang="ts">
import { computed } from "vue";
import { copilotState, resumeToolCall } from "../state";

// A destructive operation paused the turn: nothing runs until the user clicks.
const props = defineProps<{
    data: {
        callId: string;
        name: string;
        args: Record<string, any>;
        title?: string;
        detail?: string;
        decision?: "approved" | "declined";
    };
}>();

const waiting = computed(() => copilotState.running);
const decided = computed(() => props.data.decision);
</script>

<template>
    <div class="cp-widget cp-confirm">
        <div class="cp-widget-head">
            <span class="cp-widget-title">{{ data.title || "Confirm " + data.name + "?" }}</span>
            <span class="cp-widget-meta">{{ data.name }} · destructive</span>
        </div>
        <div class="cp-confirm-body">
            <div class="cp-confirm-text">{{ data.detail }}</div>
            <div class="cp-confirm-row">
                <template v-if="!decided">
                    <button class="cp-btn" :disabled="waiting" @click="resumeToolCall(data.callId, false)">Cancel</button>
                    <button class="cp-btn cp-btn-danger" :disabled="waiting" @click="resumeToolCall(data.callId, true)">Confirm</button>
                    <span class="cp-grow"></span>
                    <span class="cp-widget-meta">waits for your click</span>
                </template>
                <template v-else>
                    <span class="cp-confirm-decision">{{ decided === "approved" ? "Approved" : "Declined" }}</span>
                    <span class="cp-grow"></span>
                    <span class="cp-widget-meta">{{ decided === "approved" ? "running" : "skipped" }}</span>
                </template>
            </div>
        </div>
    </div>
</template>
