<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { useMainStore } from "../../store";
import { copilotFetchJSON } from "../fetch";
import { clockTime } from "../format";
import { hasView, viewFromArgs } from "../view";

const props = defineProps<{ props: Record<string, any> }>();
const store = useMainStore();

const counts = ref<number[]>([]);
const matched = ref(0);
const firstTs = ref(0);
const lastTs = ref(0);
const error = ref("");
let requestSeq = 0;
let refreshTimer: ReturnType<typeof setTimeout> | undefined;

const query = computed(() => {
    const args = props.props ?? {};
    return {
        buckets: Math.min(Math.max(Number(args.buckets) || 60, 10), 200),
        q: args.q,
        from: args.from,
        to: args.to,
        facet: args.facet,
        group: args.group,
        scan: args.scan,
    };
});

const bars = computed(() => {
    const top = Math.max(1, ...counts.value);
    return counts.value.map((count) => Math.max(2, Math.round((count / top) * 100)));
});
const canOpen = computed(() => hasView(viewFromArgs(props.props ?? {})));

const load = async () => {
    const mine = ++requestSeq;
    error.value = "";
    try {
        const body = await copilotFetchJSON("v1/histogram", query.value);
        if (mine !== requestSeq) return;
        counts.value = Array.isArray(body.counts) ? body.counts : [];
        matched.value = Number(body.matched ?? 0);
        firstTs.value = Number(body.first_ts ?? 0);
        lastTs.value = Number(body.last_ts ?? 0);
    } catch (err) {
        if (mine !== requestSeq) return;
        error.value = err instanceof Error ? err.message : String(err);
        counts.value = [];
    }
};

onMounted(load);
watch(() => JSON.stringify(query.value), () => void load());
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
            <span class="cp-widget-title">histogram</span>
            <span class="cp-widget-meta">{{ error ? "error" : `${matched} matched` }}</span>
            <button v-if="canOpen" class="cp-widget-action" @click="openInTable">Open in table</button>
        </div>
        <div v-if="error" class="cp-widget-error">{{ error }}</div>
        <template v-else>
            <div class="cp-bars">
                <i v-for="(height, index) in bars" :key="index" :style="{ height: height + '%' }"></i>
            </div>
            <div v-if="firstTs && lastTs" class="cp-axis">
                <span>{{ clockTime(firstTs) }}</span>
                <span>{{ clockTime(lastTs) }}</span>
            </div>
        </template>
    </div>
</template>
