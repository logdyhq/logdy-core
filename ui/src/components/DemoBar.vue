<script setup lang="ts">
import { useMainStore } from '../store';
import { globalEventBus } from '../event_bus';

defineEmits<{
    (e: 'start'): void,
    (e: 'stop'): void,
    (e: 'add'): void,
    (e: 'mode', mode: "json" | "string"): void,
}>()

// Queries that match the demo data (see generateData in demo.ts) and are covered
// by the e2e suite. They are the quickest way to see what a query looks like.
const examples = [
    { label: 'errors only', query: 'level == "error"' },
    { label: 'GET requests', query: 'method == "GET"' },
    { label: 'slow (> 150ms)', query: 'duration > 150' },
    { label: 'errors over 100ms', query: 'level == "error" and duration > 100' },
    { label: 'functions', query: '@contains(url, "https")' },
]

const applyExample = (query: string) => {
    globalEventBus.emit('searchbar-update', query)
}
</script>

<template>
    <div class="demo-bar">
        <div class="demo-controls">
            <span>Demo mode</span>
            <button @click="$emit('start')" :disabled="useMainStore().demoStatus === 'started'">Start</button>
            <button @click="$emit('stop')" :disabled="useMainStore().demoStatus === 'stopped'">Stop</button>
            <button @click="$emit('add')">Add 100 messages</button>
            <button @click="$emit('mode', 'json')" :disabled="useMainStore().demoContent === 'json'">Produce JSON</button>
            <button @click="$emit('mode', 'string')" :disabled="useMainStore().demoContent === 'string'">Produce
                string</button>
        </div>
        <div class="demo-examples">
            <span>Try a query:</span>
            <button v-for="example in examples" :key="example.query" class="example" :title="example.query"
                @click="applyExample(example.query)">{{ example.label }}</button>
        </div>
    </div>
</template>

<style lang="scss">
.demo {
    .top-bar {
        padding-top: 74px !important;
    }
}

.demo-bar {
    position: fixed;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    top: 0;
    z-index: 10;

    width: 100%;
    font-weight: 600;

    height: 64px;
    background: var(--info-soft);
    border-bottom: 1px solid var(--line-soft);
    color: var(--font);
    font-weight: 500;

    .demo-controls,
    .demo-examples {
        display: flex;
        align-items: center;
        height: 32px;
    }

    span {
        margin-right: 12px;
    }

    button {
        padding: 4px 8px;
        font-size: 12px;
        border-radius: 7px;
        margin-right: 4px;
    }

    .demo-examples {
        span {
            opacity: .75;
            font-size: 12px;
        }

        button.example {
            background: var(--surface);
        }
    }
}
</style>
