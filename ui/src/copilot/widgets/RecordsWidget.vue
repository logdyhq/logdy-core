<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { useMainStore } from "../../store";
import { copilotFetchJSON } from "../fetch";
import { clockTime } from "../format";
import { hasView, viewFromArgs } from "../view";

const props = defineProps<{ props: Record<string, any> }>();
const store = useMainStore();

const items = ref<any[]>([]);
const error = ref("");
const loading = ref(false);
let requestSeq = 0;
let refreshTimer: ReturnType<typeof setTimeout> | undefined;

const query = computed(() => {
    const args = props.props ?? {};
    return {
        limit: Math.min(Math.max(Number(args.limit) || 5, 1), 10),
        q: args.q,
        from: args.from,
        to: args.to,
        facet: args.facet,
        order: args.order,
        scan: args.scan,
    };
});

const canOpen = computed(() => hasView(viewFromArgs(props.props ?? {})));
const queryLabel = computed(() =>
    typeof props.props?.q === "string" && props.props.q.trim() ? props.props.q.trim() : "records"
);

const load = async () => {
    const mine = ++requestSeq;
    loading.value = true;
    error.value = "";
    try {
        const body = await copilotFetchJSON("v1/records", { ...query.value, columns: 0 });
        if (mine !== requestSeq) return;
        items.value = Array.isArray(body.items) ? body.items : [];
    } catch (err) {
        if (mine !== requestSeq) return;
        error.value = err instanceof Error ? err.message : String(err);
        items.value = [];
    } finally {
        if (mine === requestSeq) loading.value = false;
    }
};

onMounted(load);
watch(() => JSON.stringify(query.value), () => void load());
// live: new records arriving through the websocket re-read the widget's query
watch(
    () => store.facetRecords,
    () => {
        if (refreshTimer) return;
        refreshTimer = setTimeout(() => {
            refreshTimer = undefined;
            void load();
        }, 2000);
    }
);

const openInTable = () => {
    if (!canOpen.value) return;
    store.copilotApplyView(viewFromArgs(props.props ?? {}));
};
</script>

<template>
    <div class="cp-widget">
        <div class="cp-widget-head">
            <span class="cp-widget-title" :title="queryLabel">{{ queryLabel }}</span>
            <span class="cp-widget-meta">{{ error ? "error" : `${items.length} rows` }}</span>
            <button v-if="canOpen" class="cp-widget-action" @click="openInTable">Open in table</button>
        </div>
        <div v-if="error" class="cp-widget-error">{{ error }}</div>
        <div v-else-if="items.length === 0" class="cp-widget-empty">{{ loading ? "Loading…" : "No rows match this query." }}</div>
        <div
            v-for="item in items"
            :key="item.seq"
            class="cp-wrow"
            :class="{ clickable: canOpen }"
            :title="canOpen ? 'Apply this view to the table' : ''"
            @click="openInTable"
        >
            <span class="cp-wrow-seq">{{ item.seq }}</span>
            <span class="cp-wrow-ts">{{ clockTime(item.ts) }}</span>
            <span class="cp-wrow-content">{{ (item.content || "").slice(0, 400) }}</span>
        </div>
    </div>
</template>
