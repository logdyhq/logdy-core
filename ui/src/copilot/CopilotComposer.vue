<script setup lang="ts">
import { computed, ref } from "vue";
import { AuiIf, ComposerPrimitiveCancel, ComposerPrimitiveInput, ComposerPrimitiveSend } from "@assistant-ui/vue";
import { useMainStore } from "../store";
import { copilotState, removeAttachment, setPermission } from "./state";
import { clockTime, usageLabel } from "./format";

const store = useMainStore();
const accessOpen = ref(false);

const contextLabel = computed(() => {
    const query = (store.searchbar || "").trim();
    const from = store.datepicker.from;
    const to = store.datepicker.to;
    const window = from || to ? `${clockTime(from * 1000)}–${clockTime(to * 1000)}` : "all time";
    const rows = store.displayRows.length;
    const label = `view · ${window} · ${rows} rows`;
    return query ? `${label} · q ${query}` : label;
});

const accessLabel = computed(() => (copilotState.permission === "read" ? "Read-only" : "Full access"));

const usageText = computed(() => usageLabel(copilotState.usage));
const recordLabel = (attachment: { seq?: number }) =>
    attachment.seq ? `record #${attachment.seq}` : "record";
const recordPreview = (text: string) => text.replace(/\s+/g, " ").slice(0, 64);

const chooseAccess = (permission: "full" | "read") => {
    setPermission(permission);
    accessOpen.value = false;
};
</script>

<template>
    <div class="cp-composer">
        <div v-if="copilotState.attachments.length" class="cp-attach" aria-label="Attached records">
            <span v-for="(attachment, index) in copilotState.attachments" :key="index" class="cp-atchip" :title="attachment.text">
                <span class="cp-atchip-name">{{ recordLabel(attachment) }}</span>
                <span class="cp-atchip-text">{{ recordPreview(attachment.text) }}</span>
                <button class="cp-atchip-x" title="Remove this record" aria-label="Remove attached record" @click="removeAttachment(index)">×</button>
            </span>
        </div>
        <div class="cp-cbox">
            <ComposerPrimitiveInput class="cp-input" placeholder="Ask about these logs…" aria-label="Message" rows="1" />
            <div class="cp-cfoot">
                <span class="cp-ctx" :title="contextLabel">
                    <span class="cp-ctxt">{{ contextLabel }}</span>
                </span>
                <div class="cp-access-wrap">
                    <button
                        class="cp-access"
                        :class="{ read: copilotState.permission === 'read' }"
                        title="What the copilot may do"
                        @click="accessOpen = !accessOpen"
                    >
                        {{ accessLabel }}<span class="cp-car">▾</span>
                    </button>
                    <div v-if="accessOpen" class="cp-menu cp-menu-up">
                        <div class="cp-menu-label">What the copilot may do</div>
                        <button class="cp-menu-item cp-menu-item-block" :class="{ on: copilotState.permission === 'full' }" @click="chooseAccess('full')">
                            <span>Full access</span>
                            <span class="cp-menu-desc">Everything you can: reads, view changes, sources, docker, buffer, layout. Destructive actions still ask.</span>
                        </button>
                        <button class="cp-menu-item cp-menu-item-block" :class="{ on: copilotState.permission === 'read' }" @click="chooseAccess('read')">
                            <span>Read-only</span>
                            <span class="cp-menu-desc">Reads and view changes only — no buffer reset, sources, docker or layout writes.</span>
                        </button>
                        <div class="cp-menu-foot">Per conversation. Switch any time.</div>
                    </div>
                </div>
                <AuiIf :condition="(s) => !s.thread.isRunning">
                    <ComposerPrimitiveSend class="cp-send" title="Send">↑</ComposerPrimitiveSend>
                </AuiIf>
                <AuiIf :condition="(s) => s.thread.isRunning">
                    <ComposerPrimitiveCancel class="cp-send cp-stop" title="Stop">■</ComposerPrimitiveCancel>
                </AuiIf>
            </div>
        </div>
        <div v-if="usageText" class="cp-usage-line">{{ usageText }}</div>
        <div v-if="copilotState.urlNotice" class="cp-notice">{{ copilotState.urlNotice }}</div>
        <div v-if="copilotState.running && copilotState.progress" class="cp-notice cp-progress">{{ copilotState.progress }}</div>
        <div v-if="copilotState.compacting" class="cp-notice cp-progress">compacting the conversation…</div>
        <div v-if="copilotState.notice" class="cp-notice">{{ copilotState.notice }}</div>
    </div>
</template>
