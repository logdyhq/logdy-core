<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { useMainStore } from "../../store";
import { copilotFetchJSON } from "../fetch";
import { viewFromArgs } from "../view";

const props = defineProps<{ props: Record<string, any> }>();
const store = useMainStore();

const facets = ref<Record<string, { value: string; count: number }[]>>({});
const records = ref(0);
const error = ref("");
let requestSeq = 0;

const query = computed(() => {
    const args = props.props ?? {};
    return {
        q: args.q,
        from: args.from,
        to: args.to,
        facet: args.facet,
        scan: args.scan,
    };
});

const groups = computed(() =>
    Object.entries(facets.value)
        .map(([name, values]) => ({
            name,
            values: [...values].sort((a, b) => b.count - a.count).slice(0, 6),
            top: Math.max(1, ...values.map((value) => value.count)),
        }))
        .slice(0, 6)
);

const load = async () => {
    const mine = ++requestSeq;
    error.value = "";
    try {
        const body = await copilotFetchJSON("v1/facets", query.value);
        if (mine !== requestSeq) return;
        facets.value = body.facets ?? {};
        records.value = Number(body.facet_records ?? 0);
    } catch (err) {
        if (mine !== requestSeq) return;
        error.value = err instanceof Error ? err.message : String(err);
        facets.value = {};
    }
};

onMounted(load);
watch(() => JSON.stringify(query.value), () => void load());

const applyFacet = (name: string, value: string) => {
    const base = viewFromArgs(props.props ?? {});
    store.copilotApplyView({ ...base, facets: [`${name}:${value}`] });
};
</script>

<template>
    <div class="cp-widget">
        <div class="cp-widget-head">
            <span class="cp-widget-title">facets</span>
            <span class="cp-widget-meta">{{ error ? "error" : `${records} rows` }}</span>
        </div>
        <div v-if="error" class="cp-widget-error">{{ error }}</div>
        <template v-else>
            <div v-for="group in groups" :key="group.name" class="cp-fgroup">
                <div class="cp-fname">{{ group.name }}</div>
                <div
                    v-for="value in group.values"
                    :key="value.value"
                    class="cp-frow"
                    title="Apply this facet to the table"
                    @click="applyFacet(group.name, value.value)"
                >
                    <span class="cp-fvalue">{{ value.value }}</span>
                    <span class="cp-ftrack"><i :style="{ width: Math.max(4, Math.round((value.count / group.top) * 100)) + '%' }"></i></span>
                    <span class="cp-fcount">{{ value.count }}</span>
                </div>
            </div>
        </template>
    </div>
</template>
