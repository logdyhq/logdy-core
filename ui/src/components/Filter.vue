<script setup lang="ts">
import { computed } from 'vue';
import { useFilterStore } from '../stores/filter';
import { useMainStore } from '../store';
import { formatOriginLabel } from '../origins';

const filterStore = useFilterStore()
const main = useMainStore()

// Browser-side over the loaded window: the counts move as the table re-reads,
// and toggling narrows the visible rows only.
const origins = computed<[string, number][]>(() => main.originCounts)
</script>
<template>
    <div class="facet">
        <div class="facet-items">
            <!-- filter-item rows are browser-side filters over the loaded
                 window; the .facet-item rows below the sidebar are the
                 buffer-wide facets and must not be confused with them -->
            <div class="facet-header">
                <span class="facet-title">
                    Origins</span>
                <span class="toggle"></span>
            </div>
            <div class="facet-item filter-item" :class="{ 'facet-selected': filterStore.filterToggle[label] }"
                @click="filterStore.toggleFilter(label)" v-for="[label, k] in origins" :key="label">
                <div class="facet-label" :title="formatOriginLabel(label)">{{ formatOriginLabel(label) }}</div>
                <div class="facet-val">{{ k }}</div>
            </div>
        </div>
    </div>
</template>
