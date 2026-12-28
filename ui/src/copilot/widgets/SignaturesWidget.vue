<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { useMainStore } from "../../store";
import { copilotFetchJSON } from "../fetch";
import { hasView, viewFromArgs } from "../view";

const props = defineProps<{ props: Record<string, any> }>();
const store = useMainStore();

const signatures = ref<any[]>([]);
const error = ref("");
let requestSeq = 0;

const query = computed(() => {
    const args = props.props ?? {};
    return {
        limit: Math.min(Math.max(Number(args.limit) || 5, 1), 100),
        q: args.q,
        from: args.from,
        to: args.to,
        facet: args.facet,
        scan: args.scan,
    };
});

const canOpen = computed(() => hasView(viewFromArgs(props.props ?? {})));

const load = async () => {
    const mine = ++requestSeq;
    error.value = "";
    try {
        const body = await copilotFetchJSON("v1/signatures", query.value);
        if (mine !== requestSeq) return;
        signatures.value = Array.isArray(body.signatures) ? body.signatures : [];
    } catch (err) {
        if (mine !== requestSeq) return;
        error.value = err instanceof Error ? err.message : String(err);
        signatures.value = [];
    }
};

onMounted(load);
watch(() => JSON.stringify(query.value), () => void load());

const openInTable = () => {
    if (!canOpen.value) return;
    store.copilotApplyView(viewFromArgs(props.props ?? {}));
};
</script>

<template>
    <div class="cp-widget">
        <div class="cp-widget-head">
            <span class="cp-widget-title">signatures</span>
            <span class="cp-widget-meta">{{ error ? "error" : `${signatures.length} groups` }}</span>
            <button v-if="canOpen" class="cp-widget-action" @click="openInTable">Open in table</button>
        </div>
        <div v-if="error" class="cp-widget-error">{{ error }}</div>
        <div v-else-if="signatures.length === 0" class="cp-widget-empty">No signatures.</div>
        <div v-for="sig in signatures" :key="sig.hash" class="cp-sigrow">
            <span class="cp-sigcount">{{ sig.count }}</span>
            <span class="cp-sigpat" :title="sig.pattern">{{ sig.pattern }}</span>
        </div>
    </div>
</template>
