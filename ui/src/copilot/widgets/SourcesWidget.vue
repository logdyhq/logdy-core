<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { copilotFetchJSON } from "../fetch";

const props = defineProps<{ props: Record<string, any> }>();

const detections = ref<any[]>([]);
const attachments = ref<any[]>([]);
const error = ref("");
let requestSeq = 0;

const query = computed(() => JSON.stringify(props.props ?? {}));
const attachedNames = computed(() => new Set((attachments.value || []).map((item: any) => item.source)));

const load = async () => {
    const mine = ++requestSeq;
    error.value = "";
    try {
        const body = await copilotFetchJSON("sources");
        if (mine !== requestSeq) return;
        detections.value = Array.isArray(body.detections) ? body.detections : [];
        attachments.value = Array.isArray(body.attachments) ? body.attachments : [];
    } catch (err) {
        if (mine !== requestSeq) return;
        error.value = err instanceof Error ? err.message : String(err);
        detections.value = [];
        attachments.value = [];
    }
};

onMounted(load);
watch(query, () => void load());
</script>

<template>
    <div class="cp-widget">
        <div class="cp-widget-head">
            <span class="cp-widget-title">sources</span>
            <span class="cp-widget-meta">{{ error ? "error" : `${detections.length} detected · ${attachments.length} attached` }}</span>
        </div>
        <div v-if="error" class="cp-widget-error">{{ error }}</div>
        <div v-else-if="detections.length === 0" class="cp-widget-empty">No sources detected.</div>
        <div v-for="item in detections" :key="item.source" class="cp-sigrow">
            <span class="cp-sigcount">{{ item.matched ? "●" : "○" }}</span>
            <span class="cp-sigpat" :title="item.description">{{ item.source }}</span>
            <span class="cp-widget-meta">{{ attachedNames.has(item.source) ? "attached" : item.matched ? "available" : "missing" }}</span>
        </div>
    </div>
</template>
