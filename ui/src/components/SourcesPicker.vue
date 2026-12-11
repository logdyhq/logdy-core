<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { client } from "../api"
import { useMainStore } from '../store'
import { SourceAttachment, SourceDetection } from '../types'
import Info from "./icon/Info.vue"

const store = useMainStore()

const pickerTooltip = "Logdy detects the log sources installed on this host (docker, journald, pm2, nginx, apache, mongodb, custom files) and streams the ones you pick into its buffer, so you can browse, search and inspect them like any other log source. Stopping a source keeps the lines that were already loaded."

const detections = ref<SourceDetection[]>([])
const attachments = ref<SourceAttachment[]>([])
const selected = ref<string[]>([])
const filter = ref<string>("")
const loading = ref<boolean>(false)
const attaching = ref<boolean>(false)
const error = ref<string>("")
const notice = ref<string>("")
const loaded = ref<boolean>(false)
// set when the process runs in another mode: the endpoints answer 503 and the
// panel explains how to enable the feature instead of showing an empty list
const unavailable = ref<boolean>(false)
// per-source attach errors, kept until the next attach attempt (the API fails
// one source without failing the request)
const attachErrors = ref<Record<string, string>>({})
// log paths of which sources are expanded under the row
const expanded = ref<string[]>([])

const attachmentFor = (source: string): SourceAttachment | undefined =>
    attachments.value.find(a => a.source === source)

const isReading = (source: string): boolean => attachmentFor(source) !== undefined

const readable = computed(() => detections.value.filter(d => d.matched && d.readable))

const filtered = computed(() => {
    let needle = filter.value.trim().toLowerCase()
    // matched sources first: on a host with many descriptors the ones that are
    // actually present are the reason the panel is open
    let sorted = [...detections.value].sort((a, b) =>
        (b.matched ? 1 : 0) - (a.matched ? 1 : 0) || a.source.localeCompare(b.source))
    if (needle === "") {
        return sorted
    }
    return sorted.filter(d =>
        d.source.toLowerCase().indexOf(needle) >= 0 || (d.description || "").toLowerCase().indexOf(needle) >= 0)
})

const readingCount = computed(() => attachments.value.length)

const togglePaths = (source: string) => {
    if (expanded.value.includes(source)) {
        expanded.value = expanded.value.filter(s => s !== source)
    } else {
        expanded.value = [...expanded.value, source]
    }
}

const statusLabel = (detection: SourceDetection): string => {
    if (!detection.matched) {
        return "not present"
    }
    return detection.readable ? "readable" : "not readable"
}

const readingLabel = (source: string): string => {
    const attachment = attachmentFor(source)
    if (!attachment) {
        return ""
    }
    return `reading, ${attachment.lines} lines`
}

const readError = (res: { status: number, json?: Record<string, any> }, fallback: string): string => {
    if (res.json && typeof res.json.error === "string") {
        return res.json.error
    }
    return `${fallback} (HTTP ${res.status})`
}

const refresh = async () => {
    loading.value = true
    error.value = ""

    const res = await client.sourcesList(store.getPassword())
    loading.value = false

    if (res.status === 503) {
        detections.value = []
        attachments.value = []
        unavailable.value = true
        loaded.value = true
        error.value = readError(res, "Native sources are not enabled")
        return
    }

    unavailable.value = false
    loaded.value = true

    if (res.status !== 200) {
        detections.value = []
        error.value = readError(res, "Could not read the source list")
        return
    }

    detections.value = (res.json?.detections || []) as SourceDetection[]
    attachments.value = (res.json?.attachments || []) as SourceAttachment[]

    // a refresh can happen while the selection is stale
    selected.value = selected.value.filter(source => detections.value.some(d => d.source === source && d.matched))
}

const attach = async (sources: string[]) => {
    if (sources.length === 0) {
        return
    }

    attaching.value = true
    error.value = ""
    notice.value = ""
    attachErrors.value = {}

    const res = await client.sourcesAttach(store.getPassword(), sources)

    attaching.value = false

    if (res.status !== 200) {
        error.value = readError(res, "Could not read the selected sources")
        return
    }

    const results = (res.json?.results || []) as { source: string, attached?: SourceAttachment, error?: string }[]

    selected.value = []
    await refresh()

    // one bad source fails alone: keep its error next to its row
    const failed = results.filter(r => r.error)
    attachErrors.value = Object.fromEntries(failed.map(r => [r.source, r.error!]))

    const attached = results.filter(r => r.attached && !r.error)

    if (attached.length > 0) {
        notice.value = `Reading ${attached.length} source(s) into the buffer. Close this window to browse the logs.`
        // the whole point of picking sources is seeing their logs, so start
        // receiving instead of leaving the table paused
        if (store.receiveStatus !== "following") {
            await store.changeReceiveStatus("following")
        }
    }
}

const attachSelected = () => attach(selected.value)

const attachAllReadable = () => attach(readable.value.map(d => d.source))

const detach = async (source: string) => {
    error.value = ""
    notice.value = ""

    const res = await client.sourcesDetach(store.getPassword(), source)

    if (res.status !== 200) {
        error.value = readError(res, `Could not stop reading ${source}`)
        return
    }

    notice.value = `Stopped reading ${source}. The lines already loaded stay in the buffer.`
    await refresh()
}

onMounted(refresh)
</script>

<template>
    <div class="sources-picker">
        <h3>
            Log sources
            <Info v-tooltip="pickerTooltip" />
        </h3>

        <p class="hint" v-if="readingCount > 0">
            Reading {{ readingCount }} source(s). Lines already loaded stay in the buffer when you stop a source.
        </p>
        <p class="hint" v-else-if="!unavailable">
            Pick the sources whose logs should be loaded into Logdy's buffer.
        </p>

        <div class="toolbar">
            <input class="input grow" v-model="filter" placeholder="Filter by name or description" />
            <button @click="refresh" :disabled="loading" v-tooltip="'Detect the log sources again'">Refresh</button>
            <button @click="attachAllReadable" :disabled="readable.length === 0 || attaching"
                v-tooltip="'Start reading every readable source'">Attach all readable</button>
        </div>

        <div class="err" v-if="error">{{ error }}</div>
        <div class="notice" v-if="notice">{{ notice }}</div>

        <p class="hint" v-if="unavailable">
            Run <code>logdy service</code> to detect and stream this host's log sources.
        </p>

        <table v-if="filtered.length > 0">
            <thead>
                <tr>
                    <th></th>
                    <th>Source</th>
                    <th>Status</th>
                    <th>Log paths</th>
                    <th>Reading</th>
                    <th></th>
                </tr>
            </thead>
            <tbody>
                <tr v-for="detection in filtered" :key="detection.source" :class="{ present: detection.matched }">
                    <td>
                        <input v-if="detection.matched" type="checkbox" :value="detection.source" v-model="selected"
                            :id="'source-' + detection.source" />
                    </td>
                    <td>
                        <label :for="'source-' + detection.source">{{ detection.source }}</label>
                        <div class="muted desc">{{ detection.description }}</div>
                        <div class="err inline" v-if="attachErrors[detection.source]">{{ attachErrors[detection.source] }}
                        </div>
                    </td>
                    <td>
                        <span class="status" :class="{
                            ok: detection.matched && detection.readable,
                            bad: detection.matched && !detection.readable,
                            absent: !detection.matched,
                        }">{{ statusLabel(detection) }}</span>
                        <div class="hint-inline" v-if="detection.hint">{{ detection.hint }}</div>
                    </td>
                    <td>
                        <template v-if="(detection.candidates?.length || 0) > 0">
                            <button class="link" @click="togglePaths(detection.source)">
                                {{ detection.candidates?.length }} file(s) {{ expanded.includes(detection.source) ? '▾' :
                                    '▸' }}
                            </button>
                            <ul class="paths" v-if="expanded.includes(detection.source)">
                                <li v-for="path in (detection.candidates || [])" :key="path">{{ path }}</li>
                            </ul>
                        </template>
                        <span class="muted" v-else>–</span>
                    </td>
                    <td>
                        <span v-if="isReading(detection.source)" class="reading">● {{ readingLabel(detection.source)
                            }}</span>
                        <div class="muted read-type" v-if="isReading(detection.source)">{{
                            attachmentFor(detection.source)?.read_type }}</div>
                        <span v-else class="muted">–</span>
                    </td>
                    <td>
                        <button v-if="isReading(detection.source)" class="btn-sm"
                            @click="detach(detection.source)">Stop</button>
                    </td>
                </tr>
            </tbody>
        </table>

        <p class="hint" v-else-if="!loading && loaded && !unavailable">
            No log sources found on this host.
        </p>
        <p class="hint" v-else-if="loading">Detecting log sources…</p>

        <button class="btn" @click="attachSelected" :disabled="selected.length === 0 || attaching">
            {{ attaching ? "Starting…" : `Read logs (${selected.length})` }}
        </button>
    </div>
</template>

<style lang="scss" scoped>
// Same visual language as the docker picker and the settings drawer: the
// drawer's own text, muted labels and 1px separators. Status colours double up
// with a text label so they never carry meaning alone.
.sources-picker {
    font-size: 13px;
    color: var(--font);

    h3 {
        margin: 0 0 8px;
        font-size: 18px;
        font-weight: 600;
        display: flex;
        align-items: center;
        gap: 6px;
    }

    .hint {
        color: var(--text-muted, #bbb);
        margin: 4px 0 12px;
        line-height: 1.5;
    }

    .hint-inline {
        color: var(--text-muted, #bbb);
        margin-top: 3px;
        line-height: 1.4;
        max-width: 260px;
    }

    .toolbar {
        display: flex;
        gap: 10px;
        align-items: center;
        margin-bottom: 12px;
    }

    .grow {
        flex: 1;
    }

    .input {
        padding: 5px 8px;
        border-radius: 4px;
        border: 1px solid var(--hl-bg3);
        background: var(--bg-btn);
        color: var(--font);
        font-family: inherit;
        font-size: 12px;

        &::placeholder {
            color: var(--text-muted, #bbb);
        }

        &:focus {
            outline: none;
            border-color: var(--info, #4c9aff);
        }
    }

    .err,
    .notice {
        margin: 8px 0;
        padding: 6px 8px;
        border-radius: 4px;
    }

    .err {
        color: #e57777;
        background: rgba(229, 119, 119, .12);
    }

    .err.inline {
        margin: 4px 0 0;
        padding: 3px 6px;
        font-size: 11px;
    }

    .notice {
        color: #7fbf7f;
        background: rgba(127, 191, 127, .12);
    }

    code {
        background: var(--hl-bg);
        padding: 1px 4px;
        border-radius: 3px;
    }

    table {
        width: 100%;
        border-collapse: collapse;
        margin-bottom: 14px;
    }

    th,
    td {
        text-align: left;
        padding: 6px 8px;
        border-bottom: 1px solid var(--hl-bg3);
        vertical-align: top;
    }

    th {
        font-weight: 600;
        color: var(--text-muted, #bbb);
        font-size: 11px;
        text-transform: uppercase;
        letter-spacing: .04em;
    }

    tbody tr:hover {
        background: rgba(255, 255, 255, .04);
    }

    tr.present td:first-child {
        border-left: 2px solid #4caf50;
    }

    .desc {
        margin-top: 2px;
        line-height: 1.4;
        max-width: 320px;
    }

    .status {
        white-space: nowrap;
        font-weight: 600;

        &.ok {
            color: #4caf50;
        }

        &.bad {
            color: #e57777;
        }

        &.absent {
            color: var(--text-muted, #bbb);
            font-weight: 400;
        }
    }

    .muted {
        color: var(--text-muted, #bbb);
    }

    .read-type {
        font-size: 11px;
    }

    .reading {
        color: #4caf50;
        white-space: nowrap;
    }

    .link {
        background: none;
        border: none;
        color: var(--info, #4c9aff);
        cursor: pointer;
        padding: 0;
        font-size: 12px;

        &:hover {
            text-decoration: underline;
        }
    }

    .paths {
        margin: 4px 0 0;
        padding-left: 14px;

        li {
            font-family: ui-monospace, Menlo, Consolas, monospace;
            font-size: 11px;
            line-height: 1.6;
            word-break: break-all;
        }
    }

    .btn-sm {
        padding: 4px 8px;
        font-size: 12px;
    }
}
</style>
