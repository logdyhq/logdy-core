<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { client } from "../api"
import { useMainStore } from '../store'
import { DockerAttachment, DockerContainer } from '../types'
import Info from "./icon/Info.vue"

const store = useMainStore()

const pickerTooltip = "Logdy reads the logs of the containers you pick straight from the docker daemon and streams them into its buffer, so you can browse, search and inspect them like any other log source. Stopping a stream keeps the lines that were already loaded."
const tailTooltip = "How much history to load before live lines start. 0 loads no history at all; a container can have gigabytes of logs, so the whole history is best loaded from the command line with `logdy docker --tail all`."

const containers = ref<DockerContainer[]>([])
const attachments = ref<DockerAttachment[]>([])
const selected = ref<string[]>([])
const includeStopped = ref<boolean>(false)
const filter = ref<string>("")
const tail = ref<number>(1000)
const follow = ref<boolean>(true)
const loading = ref<boolean>(false)
const attaching = ref<boolean>(false)
const error = ref<string>("")
const notice = ref<string>("")
const loaded = ref<boolean>(false)

const attachmentFor = (container: DockerContainer): DockerAttachment | undefined =>
    attachments.value.find(a => a.id === container.id)

const isStreaming = (container: DockerContainer): boolean => attachmentFor(container)?.streaming === true

const filtered = computed(() => {
    let needle = filter.value.trim().toLowerCase()
    if (needle === "") {
        return containers.value
    }
    return containers.value.filter(c =>
        c.name.toLowerCase().indexOf(needle) >= 0 || c.image.toLowerCase().indexOf(needle) >= 0)
})

const streamingCount = computed(() => attachments.value.filter(a => a.streaming).length)

const statusLabel = (attachment?: DockerAttachment): string => {
    if (!attachment) {
        return ""
    }
    if (attachment.streaming) {
        return `streaming, ${attachment.messages} lines`
    }
    if (attachment.error) {
        return `stopped: ${attachment.error}`
    }
    return `finished, ${attachment.messages} lines`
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

    const res = await client.dockerContainers(store.getPassword(), includeStopped.value)
    loading.value = false
    loaded.value = true

    if (res.status !== 200) {
        containers.value = []
        error.value = readError(res, "Could not read the docker container list")
        return
    }

    containers.value = (res.json?.containers || []) as DockerContainer[]
    attachments.value = (res.json?.attachments || []) as DockerAttachment[]

    // a refresh can happen while the selection is stale
    selected.value = selected.value.filter(name => containers.value.some(c => c.name === name))
}

const toggleStopped = async () => {
    await refresh()
}

const attach = async () => {
    if (selected.value.length === 0) {
        return
    }

    attaching.value = true
    error.value = ""
    notice.value = ""

    const res = await client.dockerAttach(store.getPassword(), selected.value, {
        tail: tail.value,
        follow: follow.value,
    })

    attaching.value = false

    if (res.status !== 200) {
        error.value = readError(res, "Could not stream the selected containers")
        return
    }

    const failed = (res.json?.failed || []) as { ref: string, error: string }[]
    const attached = (res.json?.attached || []) as DockerAttachment[]

    selected.value = []
    await refresh()

    if (failed.length > 0) {
        error.value = "Could not stream: " + failed.map(f => `${f.ref} (${f.error})`).join(", ")
    }

    if (attached.length > 0) {
        notice.value = `Streaming ${attached.length} container(s) into the buffer. Close this window to browse the logs.`
        // the whole point of picking containers is seeing their logs, so start
        // receiving instead of leaving the table paused
        if (store.receiveStatus !== "following") {
            await store.changeReceiveStatus("following")
        }
    }
}

const detach = async (attachment: DockerAttachment) => {
    error.value = ""
    notice.value = ""

    const res = await client.dockerDetach(store.getPassword(), attachment.name)

    if (res.status !== 200) {
        error.value = readError(res, `Could not stop streaming ${attachment.name}`)
        return
    }

    notice.value = `Stopped streaming ${attachment.name}. The lines already loaded stay in the buffer.`
    await refresh()
}

onMounted(refresh)
</script>

<template>
    <div class="docker-picker">
        <h3>
            Docker containers
            <Info v-tooltip="pickerTooltip" />
        </h3>

        <p class="hint" v-if="streamingCount > 0">
            Streaming {{ streamingCount }} container(s). Lines already loaded stay in the buffer when you stop a stream.
        </p>
        <p class="hint" v-else>
            Pick the containers whose logs should be loaded into Logdy's buffer.
        </p>

        <div class="toolbar">
            <input class="input grow" v-model="filter" placeholder="Filter by name or image" />
            <label class="check"><input type="checkbox" v-model="includeStopped" @change="toggleStopped" /> show
                stopped</label>
            <button @click="refresh" :disabled="loading" v-tooltip="'Read the container list again'">Refresh</button>
        </div>

        <div class="err" v-if="error">{{ error }}</div>
        <div class="notice" v-if="notice">{{ notice }}</div>

        <table v-if="filtered.length > 0">
            <thead>
                <tr>
                    <th></th>
                    <th>Name</th>
                    <th>Image</th>
                    <th>Status</th>
                    <th>Logs</th>
                    <th></th>
                </tr>
            </thead>
            <tbody>
                <tr v-for="container in filtered" :key="container.id" :class="{ running: container.state === 'running' }">
                    <td>
                        <input type="checkbox" :value="container.name" v-model="selected"
                            :id="'container-' + container.id" />
                    </td>
                    <td><label :for="'container-' + container.id">{{ container.name }}</label></td>
                    <td class="muted">{{ container.image }}</td>
                    <td class="muted">{{ container.status }}</td>
                    <td>
                        <span v-if="isStreaming(container)" class="streaming">● {{ statusLabel(attachmentFor(container))
                            }}</span>
                        <span v-else-if="attachmentFor(container)" class="muted">{{
                            statusLabel(attachmentFor(container)) }}</span>
                        <span v-else class="muted">–</span>
                    </td>
                    <td>
                        <button v-if="isStreaming(container)" class="btn-sm"
                            @click="detach(attachmentFor(container)!)">Stop</button>
                    </td>
                </tr>
            </tbody>
        </table>

        <p class="hint" v-else-if="!loading && loaded">
            No docker containers found. Start one, or tick "show stopped".
        </p>
        <p class="hint" v-else-if="loading">Reading the container list…</p>

        <div class="options">
            <label>
                Load the last
                <input type="number" class="input small" v-model.number="tail" min="0" />
                lines
            </label>
            <Info v-tooltip="tailTooltip" />
            <label class="check"><input type="checkbox" v-model="follow" /> keep following new lines</label>
        </div>

        <button class="btn" @click="attach" :disabled="selected.length === 0 || attaching">
            {{ attaching ? "Starting…" : `Stream logs (${selected.length})` }}
        </button>
    </div>
</template>

<style lang="scss" scoped>
// Same visual language as the settings drawer: the drawer's own text, muted
// labels and 1px separators. The hints and the table headers used to be painted
// with --hl-bg2, a *background* token (#3f3f3f in the dark theme) on the modal's
// #373737: about 1.1:1 of contrast, which reads as "the font colour is broken".
.docker-picker {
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

    .toolbar {
        display: flex;
        gap: 10px;
        align-items: center;
        margin-bottom: 12px;
    }

    .grow {
        flex: 1;
    }

    .check {
        white-space: nowrap;
        display: inline-flex;
        align-items: center;
        gap: 5px;
        cursor: pointer;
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

    .small {
        width: 80px;
        margin: 0 4px;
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

    .notice {
        color: #7fbf7f;
        background: rgba(127, 191, 127, .12);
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

    tr.running td:first-child {
        border-left: 2px solid #4caf50;
    }

    .muted {
        color: var(--text-muted, #bbb);
    }

    .streaming {
        color: #4caf50;
    }

    .options {
        display: flex;
        align-items: center;
        gap: 10px;
        margin: 6px 0 14px;
    }

    .btn-sm {
        padding: 4px 8px;
        font-size: 12px;
    }
}
</style>
