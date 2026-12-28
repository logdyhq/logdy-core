<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { copilotFetchJSON } from "../fetch";

const props = defineProps<{ props: Record<string, any> }>();

const url = ref("");
const error = ref("");
let requestSeq = 0;

const query = computed(() => {
    const args = props.props ?? {};
    return { q: args.q, from: args.from, to: args.to, record: args.record };
});

const load = async () => {
    const mine = ++requestSeq;
    error.value = "";
    try {
        const body = await copilotFetchJSON("v1/ui-link", query.value);
        if (mine !== requestSeq) return;
        url.value = typeof body.url === "string" ? body.url : "";
    } catch (err) {
        if (mine !== requestSeq) return;
        error.value = err instanceof Error ? err.message : String(err);
    }
};

onMounted(load);
watch(() => JSON.stringify(query.value), () => void load());
</script>

<template>
    <div class="cp-widget">
        <div class="cp-widget-head">
            <span class="cp-widget-title">link</span>
            <span class="cp-widget-meta">ui_link</span>
        </div>
        <div v-if="error" class="cp-widget-error">{{ error }}</div>
        <div v-else class="cp-linkrow">
            <span class="cp-linkurl" :title="url">{{ url }}</span>
            <a v-if="url" class="cp-widget-action" :href="url" target="_blank" rel="noreferrer">Open</a>
        </div>
    </div>
</template>
