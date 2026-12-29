<script setup lang="ts">
import { computed } from "vue";
import { useAuiState } from "@assistant-ui/vue";
import WidgetPart from "./WidgetPart.vue";
import ViewChip from "./ViewChip.vue";
import ConfirmCard from "./ConfirmCard.vue";
import ErrorPart from "./ErrorPart.vue";
import ThinkingBlock from "./ThinkingBlock.vue";
import UsageLine from "./UsageLine.vue";
import SummaryPart from "./SummaryPart.vue";

// The copilot's structured parts: a widget (a live view of a query), a view
// change, a confirmation card, an error. Data parts only ever come from the
// closed catalog the runtime routes by name.
const part = useAuiState((s) => (s.part.type === "data" ? s.part : null));
const name = computed(() => part.value?.name ?? "");
const data = computed<any>(() => part.value?.data ?? {});
</script>

<template>
    <WidgetPart
        v-if="name === 'widget'"
        :call-id="data.callId"
        :kind="data.kind"
        :props="data.props ?? {}"
    />
    <ViewChip
        v-else-if="name === 'view'"
        :call-id="data.callId"
        :props="data.props ?? {}"
        :undone="!!data.undone"
    />
    <ConfirmCard v-else-if="name === 'confirm'" :data="data" />
    <ThinkingBlock v-else-if="name === 'thinking'" :text="data.text ?? ''" :done="!!data.done" />
    <SummaryPart v-else-if="name === 'summary'" :text="data.text ?? ''" :replaced="data.replaced ?? 0" />
    <UsageLine
        v-else-if="name === 'usage'"
        :input="data.input ?? 0"
        :output="data.output ?? 0"
        :cached="data.cached ?? 0"
        :context="data.context ?? 0"
        :window="data.window ?? 0"
    />
    <ErrorPart v-else-if="name === 'error'" :message="data.message ?? 'The copilot failed.'" />
    <pre v-else class="cp-json">{{ JSON.stringify(data) }}</pre>
</template>
