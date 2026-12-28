<script setup lang="ts">
import RecordsWidget from "../widgets/RecordsWidget.vue";
import HistogramWidget from "../widgets/HistogramWidget.vue";
import SignaturesWidget from "../widgets/SignaturesWidget.vue";
import FacetsWidget from "../widgets/FacetsWidget.vue";
import SourcesWidget from "../widgets/SourcesWidget.vue";
import LinkWidget from "../widgets/LinkWidget.vue";

defineProps<{ kind: string; props: Record<string, any>; callId?: string }>();
</script>

<template>
    <RecordsWidget v-if="kind === 'records'" :props="props" />
    <HistogramWidget v-else-if="kind === 'histogram'" :props="props" />
    <SignaturesWidget v-else-if="kind === 'signatures'" :props="props" />
    <FacetsWidget v-else-if="kind === 'facets'" :props="props" />
    <SourcesWidget v-else-if="kind === 'sources'" :props="props" />
    <LinkWidget v-else-if="kind === 'link'" :props="props" />
    <pre v-else class="cp-json">{{ JSON.stringify(props) }}</pre>
</template>
