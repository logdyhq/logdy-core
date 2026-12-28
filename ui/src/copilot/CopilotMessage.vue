<script setup lang="ts">
import { MessagePrimitiveParts, MessagePrimitiveRoot, useAuiState } from "@assistant-ui/vue";
import TextPart from "./parts/TextPart.vue";
import ToolChip from "./parts/ToolChip.vue";
import DataPart from "./parts/DataPart.vue";

const role = useAuiState((s) => s.message.role);
</script>

<template>
    <MessagePrimitiveRoot class="cp-msg" :class="'cp-msg-' + role">
        <span v-if="role === 'assistant'" class="cp-avatar" aria-hidden="true">✦</span>
        <div class="cp-msg-body">
            <MessagePrimitiveParts>
                <template #text><TextPart /></template>
                <template #tool-call><ToolChip /></template>
                <template #data><DataPart /></template>
            </MessagePrimitiveParts>
        </div>
    </MessagePrimitiveRoot>
</template>
