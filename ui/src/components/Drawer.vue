<script setup lang="ts">
import { Row } from '../types';
import { Layout } from "../config"
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import ArrowUp from './icon/ArrowUp.vue'
import ArrowDown from './icon/ArrowDown.vue'
import Clipboard from './icon/Clipboard.vue'
import { startDraggingDrawer } from '../dragging';
import { useMainStore } from '../store';
import { parseJsonSafe } from '../utils';
import VueJsonPretty from 'vue-json-pretty';
import 'vue-json-pretty/lib/styles.css';
import { attachRecord as attachCopilotRecord, setOpen as setCopilotOpen } from '../copilot/state';

const props = withDefaults(defineProps<{
    row?: Row,
    layout?: Layout
}>(), {})

const showRaw = ref<boolean>(false)

const emit = defineEmits<{
    (e: 'close'): void
    (e: 'add-column', path: string, kind?: string): void
}>()

/** Hands this record to the copilot: attached to the next message and the rail
 *  opened. The drawer closes so the rail shows its composer (an open drawer
 *  collapses the rail to a strip) with the record chip on it. */
const askCopilot = () => {
    if (!props.row) {
        return
    }
    if (attachCopilotRecord(props.row.msg)) {
        setCopilotOpen(true)
        emit('close')
    }
}

const copyToClipboard = (value: string | undefined) => {
    if (!value) {
        return
    }
    navigator.clipboard.writeText(value)
}

// ---- JSON fields: the leaf paths of the row's JSON, ready to become columns

type JsonField = {
    /** dotted path through the JSON: context.operationName */
    path: string
    /** value preview for the row, truncated */
    preview: string
    /** the value's type, offered as the new column's type */
    kind: string
}

const PREVIEW_LIMIT = 60

/** The type a field's values show: what the new column declares. */
const kindOfValue = (value: unknown): string => {
    if (typeof value === "number") {
        return "number"
    }
    if (typeof value === "boolean") {
        return "bool"
    }
    if (typeof value === "string" && /^\d{4}-\d{2}-\d{2}[T ]/.test(value)) {
        return "timestamp"
    }
    return "string"
}

const previewValue = (value: unknown): string => {
    if (typeof value === "string") {
        return value
    }
    if (value === null) {
        return "null"
    }
    return String(value)
}

/**
 * Flattens an object to its leaf paths. Containers recurse (arrays count by
 * index); an empty object or array is a leaf — its shape is the value.
 */
const flattenLeaves = (value: unknown, prefix = "", out: JsonField[] = []): JsonField[] => {
    if (value !== null && typeof value === "object") {
        const entries: [string, unknown][] = Array.isArray(value)
            ? value.map((child, index) => [String(index), child])
            : Object.entries(value)

        if (entries.length === 0) {
            out.push({ path: prefix, preview: JSON.stringify(value), kind: "string" })
            return out
        }
        for (const [key, child] of entries) {
            flattenLeaves(child, prefix ? `${prefix}.${key}` : key, out)
        }
        return out
    }

    if (prefix === "") {
        return out // a scalar root names no field
    }
    const preview = previewValue(value)

    out.push({
        path: prefix,
        preview: preview.length > PREVIEW_LIMIT ? preview.slice(0, PREVIEW_LIMIT - 1) + "…" : preview,
        kind: kindOfValue(value),
    })
    return out
}

const jsonFields = computed<JsonField[]>(() => {
    const content = props.row?.msg.json_content

    return content === undefined || content === null ? [] : flattenLeaves(content)
})

/** A path is covered when a column already carries that name. */
const covered = (path: string): boolean =>
    (props.layout?.columns ?? []).some(col => col.name === path)

// ---- the field context menu (right click, or the + button for the clicky)

const fieldMenu = ref<{ x: number, y: number, path: string } | null>(null)
const fieldMenuEl = ref<HTMLElement | null>(null)

const openFieldMenu = (event: MouseEvent, path: string) => {
    fieldMenu.value = { x: event.clientX, y: event.clientY, path }
}

const addColumnFromMenu = () => {
    const path = fieldMenu.value?.path
    fieldMenu.value = null
    if (path) {
        emit("add-column", path, jsonFields.value.find(f => f.path === path)?.kind)
    }
}

const copyFieldFromMenu = () => {
    const path = fieldMenu.value?.path
    fieldMenu.value = null
    copyToClipboard(path)
}

const onDocClick = (event: MouseEvent) => {
    if (!fieldMenu.value || fieldMenuEl.value?.contains(event.target as Node)) {
        return
    }
    fieldMenu.value = null
}

const onDocKey = (event: KeyboardEvent) => {
    if (fieldMenu.value && event.key === "Escape") {
        fieldMenu.value = null
    }
}

onMounted(() => {
    document.addEventListener("click", onDocClick)
    document.addEventListener("keydown", onDocKey)
})

onBeforeUnmount(() => {
    document.removeEventListener("click", onDocClick)
    document.removeEventListener("keydown", onDocKey)
})

</script>

<template>
    <div class="drawer" v-if="row" :style="{ width: useMainStore().layout.settings.drawerColWidth + 'px' }">
        <div class="resize-handle" @mousedown="startDraggingDrawer"></div>
        <div class="inner-drawer">
            <div class="header">
                <div style="margin-right: 10px;">
                    <ArrowUp /> Next /
                    <ArrowDown /> Prev
                </div>

                <button @click="$emit('close')">Close <kbd>Esc</kbd></button>
            </div>
            <div>
                <button @click="useMainStore().filterCorrelated(row.msg)"
                    :disabled="!row.msg.correlation_id && !layout?.settings.correlationIdField">
                    Display correlated lines
                </button>
                <button @click="useMainStore().showContext(row.msg.seq || 0)"
                    :disabled="!row.msg.seq"
                    v-tooltip="'Show the records around this one, with the filters lifted'"
                    style="margin-left: 5px">
                    Show context
                </button>
                <button @click="useMainStore().resetCorrelationFilter()" v-if="useMainStore().correlationFilter"
                    style="margin-left: 5px">
                    Reset correlation filter
                </button>
                <button @click="askCopilot" :disabled="!row.msg.seq && !row.msg.content"
                    v-tooltip="'Attach this record to the copilot and open the chat'" style="margin-left: 5px">
                    ✦ Ask copilot
                </button>
            </div>
            <hr />
            <h3>Table columns</h3>
            <div v-for="col, k in layout?.columns.filter(c => !c.hidden)">
                <h4 v-tooltip="'Click to copy'" style="display: inline;"
                    @click="copyToClipboard(row.cells[k]?.text || row.cells[k]?.error)">{{
                        col.name }}
                    <Clipboard :class="'clipboard'" />
                </h4>
                <pre v-if="!row.cells[k] || !row.cells[k].isJson || parseJsonSafe(row.cells[k].text) === undefined">{{
                    row.cells[k]?.text || row.cells[k]?.error }}</pre>
                <pre v-else><VueJsonPretty :theme="'dark'" :data="parseJsonSafe(row.cells[k].text)"></VueJsonPretty></pre>
            </div>
            <h3>Non-table fields</h3>
            <div v-for="col, k in layout?.columns.filter(c => c.hidden)">
                <h4 v-tooltip="'Click to copy'" style="display: inline;"
                    @click="copyToClipboard(row.fields[k]?.text || row.fields[k]?.error)">{{
                        col.name }}
                    <Clipboard :class="'clipboard'" />
                </h4>
                <pre
                    v-if="!row.fields[k] || !row.fields[k].isJson || parseJsonSafe(row.fields[k].text) === undefined">{{
                        row.fields[k]?.text || row.fields[k]?.error }}</pre>
                <pre v-else><VueJsonPretty :theme="'dark'" :data="parseJsonSafe(row.fields[k].text)"></VueJsonPretty></pre>
            </div>
            <h4 v-if="jsonFields.length > 0" class="json-fields-title">JSON fields</h4>
            <div class="json-fields" v-if="jsonFields.length > 0">
                <!-- right click (or the + button) turns a field into a table
                     column; a field the table already shows is marked instead -->
                <div class="json-field" v-for="field in jsonFields" :key="field.path"
                    @contextmenu.prevent="openFieldMenu($event, field.path)">
                    <button v-if="!covered(field.path)" class="field-add" title="Add as column"
                        @click.stop="emit('add-column', field.path, field.kind)">+</button>
                    <div class="field-body">
                        <span class="field-path" :title="field.path">{{ field.path }}</span>
                        <span class="field-preview" :title="field.preview">{{ field.preview }}</span>
                    </div>
                    <span v-if="covered(field.path)" class="field-chip">in table</span>
                </div>
            </div>
            <!-- position: fixed, so the scrolling drawer cannot clip it: no
                 ancestor here creates a containing block -->
            <div v-if="fieldMenu" class="field-menu" ref="fieldMenuEl"
                :style="{ top: fieldMenu.y + 'px', left: fieldMenu.x + 'px' }">
                <button class="field-menu-item" @click="addColumnFromMenu">Add as column</button>
                <button class="field-menu-item" @click="copyFieldFromMenu">Copy field name</button>
            </div>
            <hr />
            <button @click="showRaw = !showRaw">Show/hide raw message</button>
            <div v-if="showRaw">
                <div v-if="row.msg.is_json">
                    <h4 v-tooltip="'Click to copy'" style="display: inline;"
                        @click="copyToClipboard(JSON.stringify(row.msg.json_content))">
                        Raw message (JSON)
                        <Clipboard :class="'clipboard'" />
                    </h4>
                    <pre><VueJsonPretty  :theme="'dark'" :data="row.msg.json_content"></VueJsonPretty></pre>
                </div>
                <div v-if="!row.msg.is_json" class="raw">
                    <h4 v-tooltip="'Click to copy'" style="display: inline;" @click="copyToClipboard(row.msg.content)">
                        Raw message
                        <Clipboard :class="'clipboard'" />
                    </h4>
                    <pre><code>{{ row.msg.content }}</code></pre>
                </div>
                <div v-if="row.msg.timing" class="raw">
                    <h4 v-tooltip="'Click to copy'" style="display: inline;"
                        @click="copyToClipboard(JSON.stringify(row.msg.timing))">
                        Timing
                        <Clipboard :class="'clipboard'" />
                    </h4>
                    <pre><VueJsonPretty  :theme="'dark'" :data="row.msg.timing"></VueJsonPretty></pre>
                </div>
                <div v-if="row.msg.origin?.port" class="raw">
                    <h4 v-tooltip="'Click to copy'" style="display: inline;"
                        @click="copyToClipboard(row.msg.origin?.port)">
                        Origin port
                        <Clipboard :class="'clipboard'" />
                    </h4>
                    <pre><code>{{ row.msg.origin?.port }}</code></pre>
                </div>
                <div v-if="row.msg.origin?.api_source" class="raw">
                    <h4 v-tooltip="'Click to copy'" style="display: inline;"
                        @click="copyToClipboard(row.msg.origin?.api_source)">
                        Origin API
                        <Clipboard :class="'clipboard'" />
                    </h4>
                    <pre><code>{{ row.msg.origin?.api_source }}</code></pre>
                </div>
                <div v-if="row.msg.origin?.file" class="raw">
                    <h4 v-tooltip="'Click to copy'" style="display: inline;"
                        @click="copyToClipboard(row.msg.origin?.file)">
                        Origin filename
                        <Clipboard :class="'clipboard'" />
                    </h4>
                    <pre><code>{{ row.msg.origin?.file }}</code></pre>
                </div>
            </div>
            <div style="margin-bottom: 80px;">
                <!-- It's a spacer div, leave it here -->
                &nbsp;
            </div>
        </div>
    </div>
</template>

<style scoped lang="scss">
.drawer {
    right: 0;
    top: 0;
    height: 100%;
    background: var(--surface);
    border-left: 1px solid var(--line-soft);
    box-shadow: var(--shadow-lg);
    z-index: 999;
    padding: 10px;
    padding-left: 0px;
    padding-top: 0;

    .resize-handle {
        background: var(--hl-bg);
        width: 3px;
        cursor: ew-resize;
        height: 100%;
        float: left;
        margin-right: 10px;
    }

    h4,
    h3 {
        margin: 2px;
        cursor: pointer;

        .clipboard {
            visibility: hidden;
        }

        &:hover {
            .clipboard {
                visibility: visible !important;
            }
        }
    }

    .inner-drawer {
        padding-top: 20px;
        height: 100%;
        overflow-y: scroll;
        padding-bottom: 20px;


        .header {
            display: flex;
            align-items: center;
            float: right;
        }
    }

    pre {
        margin: 6px 0;
        padding: 10px;
        background: var(--bg);
        border: 1px solid var(--line-soft);
        border-radius: 8px;
        font-family: 'Roboto Mono', ui-monospace, Menlo, monospace;
        font-size: 11.5px;
        white-space: pre-wrap;
    }

    .json-fields-title {
        margin-top: 12px;
        cursor: default;
    }

    .json-fields {
        margin: 4px 0 8px;
    }

    .json-field {
        display: flex;
        align-items: center;
        gap: 8px;
        padding: 3px 6px;
        border-radius: 6px;
        min-width: 0;
        cursor: context-menu;

        &:hover {
            background: var(--hl-bg);
        }

        .field-add {
            visibility: hidden;
            flex: 0 0 auto;
            width: 18px;
            height: 18px;
            padding: 0;
            border: 1px solid var(--line);
            border-radius: 5px;
            background: var(--surface);
            color: var(--text-muted);
            font-size: 13px;
            line-height: 1;
            cursor: pointer;
        }

        &:hover .field-add {
            visibility: visible;
        }

        .field-body {
            display: flex;
            align-items: baseline;
            gap: 8px;
            flex-wrap: wrap;
            min-width: 0;
        }

        .field-path {
            font-family: ui-monospace, Menlo, Consolas, monospace;
            font-size: 12px;
        }

        .field-preview {
            color: var(--text-muted);
            font-size: 11px;
            max-width: 260px;
            white-space: nowrap;
            overflow: hidden;
            text-overflow: ellipsis;
        }

        .field-chip {
            flex: 0 0 auto;
            font-size: 10px;
            color: var(--text-muted);
            background: var(--hl-bg);
            border-radius: 4px;
            padding: 1px 6px;
        }
    }
}

// the field menu is fixed-positioned at the cursor (the scrolling drawer
// cannot clip it); quiet dropdown language: rounded card, hairline border, shadow
.field-menu {
    position: fixed;
    z-index: 10050;
    min-width: 160px;
    display: flex;
    flex-direction: column;
    gap: 2px;
    padding: 5px;
    background: var(--surface);
    border: 1px solid var(--line);
    border-radius: 10px;
    box-shadow: var(--shadow);

    .field-menu-item {
        padding: 6px 10px;
        border: none;
        border-radius: 6px;
        background: transparent;
        color: var(--font);
        font-size: 12px;
        text-align: left;
        cursor: pointer;

        &:hover {
            background: var(--hl-bg);
        }
    }
}
</style>