<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { extractCell, type ColumnType } from '../rows'
import type { Column } from '../types'

const emit = defineEmits<{
    (e: 'add-columns', specs: Array<{ name: string, from: string, type: string }>): void
    /** The load wizard's output: the whole layout is replaced by this pick,
     *  with the optional per-line parser for plain-text sources. */
    (e: 'replace-columns', payload: { specs: Array<{ name: string, from: string, type: string }>, parser?: string }): void
}>()
import { client } from "../api"
import { useMainStore } from '../store'
import { SourceAttachment, SourceDetection, SourceItem } from '../types'
import Info from "./icon/Info.vue"

const store = useMainStore()

const pickerTooltip = "Logdy detects the log sources installed on this host (docker, journald, pm2, nginx, apache, mongodb, custom files) and streams the ones you pick into its buffer, so you can browse, search and inspect them like any other log source. A source with files or services expands into the concrete things to load — pick the nginx files, the docker containers, the systemd units. Stopping a source removes its lines from the buffer."

const detections = ref<SourceDetection[]>([])
const attachments = ref<SourceAttachment[]>([])
// item-level selection: source -> the checked item ids. Whole sources (push,
// stream, exec) have no items and are simply checked as a name.
const selectedItems = ref<Record<string, string[]>>({})
const selectedWhole = ref<string[]>([])
const filter = ref<string>("")

// The panel tracks what is loading: a poll keeps the line counts (and the
// load progress) moving while the modal is open.
let poll: ReturnType<typeof setInterval> | undefined
onUnmounted(() => {
    if (poll !== undefined) {
        clearInterval(poll)
        poll = undefined
    }
})

// ---- the columns wizard: one flow for ALL picked files. Sample them
// together, see in which files each field appears, and turn the fields into
// declarative columns — no JavaScript per column.

type WizardField = { path: string, kind: string, sample: string }
type WizardSample = { item: string, label: string, lines: string[], fields: WizardField[], error?: string }
type WizardMerged = WizardField & { files: string[] }

const wizardOpen = ref(false)
const wizardLoading = ref(false)
const wizardError = ref("")
const wizardSamples = ref<WizardSample[]>([])
const wizardMode = ref<"fields" | "mapping" | "parser">("fields")
const wizardFilter = ref("")
const wizardSelected = ref<Record<string, boolean>>({})
const wizardTypes = ref<Record<string, string>>({})
const wizardMapping = ref<string>(`{
  "operation": "context.operationName",
  "duration": { "from": "context.duration", "type": "number" }
}`)

/** The file items the wizard covers: the picked ones, else everything. */
const wizardScope = (): Array<{ source: string, item: SourceItem }> => {
    const out: Array<{ source: string, item: SourceItem }> = []
    for (const detection of detections.value) {
        const pickedWhole = selectedWhole.value.includes(detection.source)
        for (const item of itemsFor(detection)) {
            if (item.kind !== "file") {
                continue
            }
            if (pickedWhole || itemChecked(detection.source, item.id)) {
                out.push({ source: detection.source, item })
            }
        }
    }
    return out
}

/** A field is worth suggesting when it looks like a column people want. */
const isSuggested = (path: string, kind: string): boolean =>
    kind === "timestamp" ||
    /^(level|severity|message|msg|text|log)$/i.test(path.split(".").pop() ?? "")

/** The fields of every sampled file, merged: one row per path, with the
 *  files it appears in. Suggested fields first, then the common ones. */
const wizardMerged = computed<WizardMerged[]>(() => {
    const byPath = new Map<string, WizardMerged>()
    for (const sample of wizardSamples.value) {
        for (const field of sample.fields) {
            let merged = byPath.get(field.path)
            if (!merged) {
                merged = { path: field.path, kind: field.kind, sample: field.sample, files: [] }
                byPath.set(field.path, merged)
            }
            if (!merged.files.includes(sample.label)) {
                merged.files.push(sample.label)
            }
            if (merged.kind !== field.kind) {
                merged.kind = "mixed"
            }
            if (!merged.sample) {
                merged.sample = field.sample
            }
        }
    }

    return [...byPath.values()].sort((a, b) => {
        const sa = isSuggested(a.path, a.kind) ? 0 : 1
        const sb = isSuggested(b.path, b.kind) ? 0 : 1
        if (sa !== sb) {
            return sa - sb
        }
        if (a.files.length !== b.files.length) {
            return b.files.length - a.files.length
        }
        return a.path.localeCompare(b.path)
    })
})

const wizardVisibleFields = computed(() => {
    const needle = wizardFilter.value.trim().toLowerCase()
    return needle === ""
        ? wizardFields.value
        : wizardFields.value.filter(f => f.path.toLowerCase().includes(needle))
})

/** The pick a load wizard is configuring: sources, item map and the files
 *  to sample. Set by startLoad; the wizard fills the columns, the load then
 *  runs from scratch (reset). */
type PendingLoad = {
    sources: string[]
    items?: Record<string, string[]>
    follow: boolean
    fileCount: number
    bytes: number
    scope: Array<{ source: string, item: SourceItem }>
}
const pendingLoad = ref<PendingLoad | null>(null)
/** Editing the current load's columns: the wizard reopens on the loaded
 *  files, applying replaces the layout and keeps the buffer. */
const editing = ref(false)

/** The per-line parser, for plain-text files: a JS function returning an
 *  object of fields. Code text + the fields its last run produced. */
const parserCode = ref<string>("")
const parserMerged = ref<WizardMerged[] | null>(null)
const parserError = ref("")
const parserRan = ref(false)

const flattenParserObject = (object: any, prefix: string, out: Record<string, string>): void => {
    if (object === null || typeof object !== "object") {
        if (prefix !== "") {
            out[prefix] = object === null || object === undefined ? "" : String(object)
        }
        return
    }
    for (const [key, value] of Object.entries(object)) {
        flattenParserObject(value, prefix ? prefix + "." + key : key, out)
    }
}

const parserKindOf = (value: string): string => {
    if (/^\d{4}-\d{2}-\d{2}[T ]/.test(value)) {
        return "timestamp"
    }
    if (/^\d+(\.\d+)?$/.test(value)) {
        const n = Number(value)
        // unix seconds or milliseconds, judged by magnitude
        if ((n >= 1e9 && n <= 2.2e9) || (n >= 1e12 && n <= 2.2e12)) {
            return "timestamp"
        }
        return "number"
    }
    if (value === "true" || value === "false") {
        return "bool"
    }
    return "string"
}

/** Runs the parser code over the sampled lines and merges what it yields:
 *  the same fields view the JSON path gets from the server. */
const runParser = () => {
    parserError.value = ""
    parserRan.value = false
    parserMerged.value = null

    if (parserCode.value.trim() === "") {
        parserError.value = "Write the parser first — one function (line) => ({...})."
        return
    }

    let fn: (line: string) => any
    try {
        fn = new Function("return (" + parserCode.value + ")")() as (line: string) => any
        if (typeof fn !== "function") {
            throw new Error("the code must be a function (line) => ({...})")
        }
    } catch (e: any) {
        parserError.value = String(e?.message ?? e)
        return
    }

    const byPath = new Map<string, WizardMerged>()
    for (const sample of wizardSamples.value) {
        for (const line of sample.lines) {
            let out: Record<string, string> = {}
            try {
                const result = fn(line)
                flattenParserObject(result, "", out)
            } catch (e: any) {
                parserError.value = String(e?.message ?? e)
                return
            }
            for (const [path, value] of Object.entries(out)) {
                let merged = byPath.get(path)
                if (!merged) {
                    merged = { path, kind: parserKindOf(value), sample: value, files: [] }
                    byPath.set(path, merged)
                }
                if (merged.kind !== parserKindOf(value)) {
                    merged.kind = "mixed"
                }
                if (!merged.files.includes(sample.label)) {
                    merged.files.push(sample.label)
                }
                if (!merged.sample) {
                    merged.sample = value
                }
            }
        }
    }

    parserMerged.value = [...byPath.values()]
    parserRan.value = true
    if (parserMerged.value.length === 0) {
        parserError.value = "The parser produced no fields on the sampled lines."
    }

    selectDefaults()
}

/** The starter parser for plain text: the first timestamp shape the samples
 *  carry becomes the extraction, everything else stays in message. */
const starterParser = (): string => {
    const shapes: Array<{ re: string, ts: string }> = [
        { re: "(\\d{4}-\\d{2}-\\d{2}[T ]\\d{2}:\\d{2}:\\d{2}(?:\\.\\d+)?(?:Z|[+-]\\d{2}:?\\d{2})?)", ts: "iso" },
        { re: "(\\d{2}/[A-Z][a-z]{2}/\\d{4}:\\d{2}:\\d{2}:\\d{2} [+-]\\d{4})", ts: "clf" },
        { re: "([A-Z][a-z]{2} +\\d{1,2} \\d{2}:\\d{2}:\\d{2})", ts: "syslog" },
        { re: "^(\\d{13}|\\d{10})\\b", ts: "epoch" },
    ]

    const lines = wizardSamples.value.flatMap(s => s.lines)
    for (const shape of shapes) {
        const re = new RegExp(shape.re)
        const hits = lines.filter(l => re.test(l)).length
        if (hits > 0 && hits >= lines.length / 2) {
            return `(line) => {
  const m = line.match(/${shape.re}/)
  return {
    timestamp: m ? m[1] : null,
    message: line,
  }
}`
        }
    }

    return `(line) => ({
  timestamp: null,
  message: line,
})`
}

/** The paths the previous layout had: only these exact matches are
 *  proposed again — a suggestion is a guess, a match is a fact. */
const previousPaths = computed(() => new Set(
    ((store.layout?.columns ?? []) as Array<{ from?: string }>).map(c => c.from).filter(Boolean) as string[]))

const isPrevious = (path: string): boolean => previousPaths.value.has(path)

/** Picks the columns a fresh wizard starts with: exact matches of the
 *  previous layout, then the mandatory timestamp field. */
const selectDefaults = () => {
    const previous = new Map<string, string>()
    for (const col of ((store.layout?.columns ?? []) as Array<{ from?: string, type?: string }>)) {
        if (col.from) {
            previous.set(col.from, col.type || "string")
        }
    }

    const fields = wizardFields.value
    for (const field of fields) {
        if (previous.has(field.path)) {
            wizardSelected.value[field.path] = true
            wizardTypes.value[field.path] = previous.get(field.path)!
        }
    }

    if (!timestampSpec.value && fields.length > 0) {
        const ts = fields.find(f => f.kind === "timestamp")
        if (ts) {
            wizardSelected.value[ts.path] = true
            wizardTypes.value[ts.path] = wizardType(ts.kind)
        }
    }
}

const openWizard = async () => {
    const scope = pendingLoad.value?.scope ?? wizardScope()
    wizardOpen.value = true
    wizardLoading.value = false
    wizardError.value = ""
    wizardSamples.value = []
    wizardSelected.value = {}
    wizardTypes.value = {}
    wizardMode.value = "fields"
    wizardFilter.value = ""
    parserCode.value = ""
    parserMerged.value = null
    parserError.value = ""
    parserRan.value = false

    if (scope.length === 0) {
        // no files to sample (push, journald units, whole-source attach):
        // the load runs with the raw columns only
        return
    }

    wizardLoading.value = true

    // one sample call per source, all its files at once
    const bySource = new Map<string, Array<{ source: string, item: SourceItem }>>()
    for (const entry of scope) {
        const list = bySource.get(entry.source) ?? []
        list.push(entry)
        bySource.set(entry.source, list)
    }

    const samples: WizardSample[] = []
    for (const [source, entries] of bySource) {
        const res = await client.sourcesSample(
            store.getPassword(), source, entries.map(e => e.item.id), 20)
        if (res.status !== 200 || !res.json) {
            for (const entry of entries) {
                samples.push({
                    item: entry.item.id, label: entry.item.label,
                    lines: [], fields: [], error: readError(res, "could not read the file"),
                })
            }
            continue
        }
        for (const result of (res.json.samples as any[]) ?? []) {
            const label = entries.find(e => e.item.id === result.item)?.item.label ?? result.item
            samples.push({
                item: result.item,
                label,
                lines: (result.lines as string[]) ?? [],
                fields: (result.fields as WizardField[]) ?? [],
                error: result.error,
            })
        }
    }

    wizardLoading.value = false
    wizardSamples.value = samples

    // a parser layout reopened for editing: its code, not a starter
    if (editing.value && store.layout?.parser?.tsCode) {
        wizardMode.value = "parser"
        parserCode.value = store.layout.parser.tsCode
        runParser()
        return
    }

    // no JSON fields: these are plain-text lines and need a per-line parser
    if (wizardMerged.value.length === 0) {
        wizardMode.value = "parser"
        parserCode.value = starterParser()
        runParser()
        return
    }

    selectDefaults()
}

const closeWizard = () => {
    wizardOpen.value = false
    wizardError.value = ""
}

/** The column type a detected kind becomes. */
const wizardType = (kind: string): ColumnType =>
    kind === "timestamp" || kind === "number" || kind === "bool" ? kind : "string"

/** The first sample line, decoded, for the mapping and field previews. */
const wizardFirstLine = computed<Record<string, any>>(() => {
    for (const sample of wizardSamples.value) {
        for (const line of sample.lines) {
            try {
                const parsed = JSON.parse(line)
                if (parsed && typeof parsed === "object") {
                    return parsed
                }
            } catch {
                // try the next line
            }
        }
    }
    return {}
})

/** The mapping parsed live: the specs it produces, or why it does not parse. */
const wizardMappingState = computed(() => {
    if (wizardMode.value !== "mapping") {
        return { specs: [] as Array<{ name: string, from: string, type: string }>, error: "" }
    }
    let parsed: unknown
    try {
        parsed = JSON.parse(wizardMapping.value)
    } catch (e: any) {
        return { specs: [], error: String(e?.message ?? e) }
    }
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
        return { specs: [], error: "the mapping must be a JSON object: name → path" }
    }

    const specs: Array<{ name: string, from: string, type: string }> = []
    for (const [name, value] of Object.entries(parsed as Record<string, unknown>)) {
        if (typeof value === "string") {
            specs.push({ name, from: value, type: "string" })
            continue
        }
        if (value && typeof value === "object") {
            const v = value as Record<string, unknown>
            if (typeof v.from !== "string") {
                return { specs: [], error: `"${name}" needs a "from" path` }
            }
            specs.push({ name, from: v.from, type: String(v.type ?? "string") })
            continue
        }
        return { specs: [], error: `"${name}" must be a path or { from, type }` }
    }
    return { specs, error: "" }
})

/** The fields the current wizard mode offers: the file samples' JSON fields
 *  or what the line parser produced. */
const wizardFields = computed<WizardMerged[]>(() =>
    wizardMode.value === "parser" ? (parserMerged.value ?? []) : wizardMerged.value)

const timestampSpec = computed(() =>
    wizardSpecs.value.find(spec => spec.type === "timestamp"))

/** A load can only start with a timestamp column: the chart and the timeline
 *  are built on it. A pick without files (push/journald units) has nothing to
 *  sample: it loads as it is, raw columns only. */
const loadNoFields = computed(() => (pendingLoad.value?.scope.length ?? 0) === 0)

const loadReady = computed(() =>
    loadNoFields.value ||
    (wizardSpecs.value.length > 0 && !!timestampSpec.value &&
        (wizardMode.value !== "parser" || parserRan.value)))

/** The footer button's wording: the pick's weight, or its source count when
 *  there are no files to weigh. */
const loadLabel = computed(() => {
    const load = pendingLoad.value
    if (editing.value) {
        return "Apply columns & reload"
    }
    if (!load) {
        return "Load"
    }
    if (load.scope.length === 0) {
        return `Load ${load.sources.length} source(s)`
    }
    return `Load ${load.fileCount} file(s) · ${formatSize(load.bytes)}`
})

const wizardSpecs = computed(() => {
    if (wizardMode.value === "mapping") {
        return wizardMappingState.value.specs
    }
    return wizardFields.value
        .filter(f => wizardSelected.value[f.path])
        .map(f => ({
            name: f.path,
            from: f.path,
            type: wizardTypes.value[f.path] || wizardType(f.kind),
        }))
})

/** What each spec would read out of the first sample line. */
const wizardPreview = (spec: { from: string, type: string }): string => {
    const cell = extractCell({ from: spec.from, type: spec.type } as Column, {
        json_content: wizardFirstLine.value,
    } as any)
    return cell.error ? "–" : (cell.text ?? "")
}

const applyWizard = async () => {
    const load = pendingLoad.value
    const specs = wizardSpecs.value
    if (!load || !loadReady.value || (!loadNoFields.value && specs.length === 0)) {
        return
    }
    emit("replace-columns", {
        specs,
        parser: wizardMode.value === "parser" ? parserCode.value : undefined,
    })
    // the layout must be on the server before the rows arrive: the per-line
    // parser and the column set are applied at ingest
    try {
        await client.configSave(JSON.stringify((store.layout as any).toObj(), null, "\t"), store.getPassword())
    } catch {
        // the attach still runs: the local copy holds the layout
    }
    closeWizard()
    editing.value = false
    // columns and the parser are applied at ingest: a column change is a load
    await attach(load.sources, load.items, true, load.follow)
}

/** The aggregate of every attachmentate. */
const loadProgress = computed(() => {
    let lines = 0
    let total = 0
    let loading = false
    for (const a of attachments.value) {
        lines += a.lines ?? 0
        total += a.total_lines ?? 0
        const backfilling = (a.total_lines ?? 0) > 0 && (a.lines ?? 0) < (a.total_lines ?? 0)
        const snapshotDraining = a.follow === false && !a.done
        if (backfilling || snapshotDraining) {
            loading = true
        }
    }
    return {
        lines,
        total,
        loading,
        percent: total > 0 ? Math.min(100, Math.round((lines / total) * 100)) : 0,
    }
})

// "Load" can mean two things: read the files and keep following them, or
// read them once and stop (a snapshot).
const followNew = ref(true)

// The buffer budget is a runtime setting: what the process may hold in
// memory decides how much of a big file stays loaded.
const bufferChoice = ref<string>("100000")
const bufferCustom = ref<string>("")
const applyingBuffer = ref(false)
const bufferNote = ref("")

const bufferRecords = computed(() =>
    bufferChoice.value === "custom" ? Number(bufferCustom.value || 0) : Number(bufferChoice.value))

const applyBuffer = async () => {
    const records = bufferRecords.value
    if (!Number.isFinite(records) || records <= 0) {
        return
    }
    applyingBuffer.value = true
    bufferNote.value = ""
    const res = await client.bufferLimits(store.getPassword(), records, 0)
    applyingBuffer.value = false
    if (res.status === 200) {
        bufferNote.value = `buffer set to ${records.toLocaleString()} records`
        await store.refreshBufferStats()
    } else {
        bufferNote.value = readError(res, "could not change the buffer")
    }
}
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
// sources whose item lists are expanded under the row
const expanded = ref<string[]>([])

const attachmentFor = (source: string): SourceAttachment | undefined =>
    attachments.value.find(a => a.source === source)

const isReading = (source: string): boolean => attachmentFor(source) !== undefined

const itemsFor = (detection: SourceDetection): SourceItem[] => detection.items ?? []

// The server is the truth of what is loaded: attachments[].items survives a
// panel refresh and a page reload. An attachment with no item list loaded the
// whole source, so everything under it counts as loaded.
const itemLoaded = (source: string, id: string): boolean => {
    const attachment = attachmentFor(source)
    if (!attachment) {
        return false
    }
    return !attachment.items || attachment.items.length === 0 || attachment.items.includes(id)
}

/** Size in human units, empty when unknown (units carry none). */
const formatSize = (bytes?: number): string => {
    if (!bytes || bytes <= 0) {
        return ""
    }
    const units = ["B", "KB", "MB", "GB", "TB"]
    let value = bytes
    let unit = 0
    while (value >= 1024 && unit < units.length - 1) {
        value /= 1024
        unit++
    }
    return `${unit === 0 ? value : value.toFixed(1)} ${units[unit]}`
}

/** Relative age ("2h ago"), empty when unknown. */
const formatAgo = (ms?: number): string => {
    if (!ms || ms <= 0) {
        return ""
    }
    const seconds = Math.floor((Date.now() - ms) / 1000)
    if (seconds < 60) {
        return "just now"
    }
    const minutes = Math.floor(seconds / 60)
    if (minutes < 60) {
        return `${minutes} min ago`
    }
    const hours = Math.floor(minutes / 60)
    if (hours < 24) {
        return `${hours}h ago`
    }
    const days = Math.floor(hours / 24)
    if (days < 30) {
        return `${days}d ago`
    }
    const months = Math.floor(days / 30)
    return months < 12 ? `${months}mo ago` : `${Math.floor(months / 12)}y ago`
}

// the tooltip carries what the compact row cannot: the full path and the
// exact dates behind "2h ago"
const itemTitle = (item: SourceItem): string => {
    const lines = [item.id]
    const size = formatSize(item.size)
    if (size) {
        lines.push(`size: ${size}`)
    }
    if (item.modified && item.modified > 0) {
        lines.push(`modified: ${new Date(item.modified).toLocaleString()}`)
    }
    if (item.created && item.created > 0) {
        lines.push(`created: ${new Date(item.created).toLocaleString()}`)
    }
    return lines.join("\n")
}

/** "12.4 MB · 2h ago" under the item name; empty when nothing is known. */
const itemMeta = (item: SourceItem): string => {
    const parts = [formatSize(item.size), formatAgo(item.modified)].filter(part => part !== "")

    return parts.join(" · ")
}

/**
 * A source with no items either has nothing to load (a tail source whose
 * configured files are not on disk) or loads as a whole — push, stream, exec
 * and journal sources have no per-item choice.
 */
const attachableWhole = (detection: SourceDetection): boolean =>
    detection.matched && detection.readable && itemsFor(detection).length === 0 &&
    detection.read_type !== "tail"

/** Sources that can actually load something, for "Attach all readable". */
const loadable = (detection: SourceDetection): boolean =>
    detection.matched && detection.readable &&
    (itemsFor(detection).length > 0 || attachableWhole(detection))

const readable = computed(() => detections.value.filter(loadable))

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

const toggleExpanded = (source: string) => {
    if (expanded.value.includes(source)) {
        expanded.value = expanded.value.filter(s => s !== source)
    } else {
        expanded.value = [...expanded.value, source]
    }
}

const isExpanded = (source: string): boolean => expanded.value.includes(source)

// ---- selection -----------------------------------------------------------

const checkedItems = (source: string): string[] => selectedItems.value[source] ?? []

// a loaded item is shown checked and cannot be re-attached; only picked
// (unloaded) items count toward "Load logs (N)"
const itemChecked = (source: string, id: string): boolean =>
    itemLoaded(source, id) || checkedItems(source).includes(id)

const sourceChecked = (detection: SourceDetection): boolean => {
    const items = itemsFor(detection)
    if (items.length > 0) {
        return items.every(item => itemChecked(detection.source, item.id))
    }
    return isReading(detection.source) || selectedWhole.value.includes(detection.source)
}

const sourceIndeterminate = (detection: SourceDetection): boolean => {
    const items = itemsFor(detection)
    if (items.length === 0) {
        return false
    }
    const checked = items.filter(item => itemChecked(detection.source, item.id)).length
    return checked > 0 && checked < items.length
}

// nothing left to pick: every item loaded, or a whole source already streaming
const sourceSelectionDisabled = (detection: SourceDetection): boolean => {
    const items = itemsFor(detection)
    if (items.length > 0) {
        return items.every(item => itemLoaded(detection.source, item.id))
    }
    return isReading(detection.source)
}

// The source row's checkbox is "select all of its items": a checked source row
// with the list collapsed is fine — expand it and everything is ticked. Items
// already loaded stay out of the toggle.
const toggleSource = (detection: SourceDetection) => {
    const items = itemsFor(detection)
    if (items.length > 0) {
        const unloaded = items.filter(item => !itemLoaded(detection.source, item.id))
        selectedItems.value = {
            ...selectedItems.value,
            [detection.source]: sourceChecked(detection) ? [] : unloaded.map(item => item.id),
        }
        return
    }
    selectedWhole.value = selectedWhole.value.includes(detection.source)
        ? selectedWhole.value.filter(s => s !== detection.source)
        : [...selectedWhole.value, detection.source]
}

const toggleItem = (source: string, id: string) => {
    if (itemLoaded(source, id)) {
        return
    }
    const checked = checkedItems(source)
    selectedItems.value = {
        ...selectedItems.value,
        [source]: checked.includes(id) ? checked.filter(i => i !== id) : [...checked, id],
    }
}

/** How many checkboxes are ticked and still loadable; a checked whole source counts as one. */
const selectionCount = computed(() => {
    let count = selectedWhole.value.filter(source => !isReading(source)).length
    for (const [source, ids] of Object.entries(selectedItems.value)) {
        count += ids.filter(id => !itemLoaded(source, id)).length
    }
    return count
})

// ---- statuses -----------------------------------------------------------

const statusLabel = (detection: SourceDetection): string => {
    if (!detection.matched) {
        return "not present"
    }
    if (!detection.readable) {
        return "not readable"
    }
    if (itemsFor(detection).length > 0) {
        return "readable"
    }
    // a tail source whose files are not on disk has nothing to load; a source
    // without per-item choice is simply ready to stream
    return detection.read_type === "tail" ? "nothing to load" : "ready"
}

const statusClass = (detection: SourceDetection) => ({
    ok: detection.matched && detection.readable && statusLabel(detection) !== "nothing to load",
    bad: detection.matched && !detection.readable,
    absent: !detection.matched,
    dim: statusLabel(detection) === "nothing to load",
})

/** "N files" / "N services" for the item count badge. */
const itemCountLabel = (detection: SourceDetection): string => {
    const items = itemsFor(detection)
    const unit = items.some(item => item.kind === "unit") ? "service" : "file"
    return `${items.length} ${unit}${items.length === 1 ? "" : "s"}`
}

/** The containing directory of a file item, for the compact row. */
const itemDir = (item: SourceItem): string =>
    item.kind === "file" ? item.id.slice(0, Math.max(0, item.id.length - item.label.length - 1)) : ""

/** What the panel has loaded: the files, their sizes and the record count —
 *  "Loaded 6 files · 85.7 MB · 352,897 records". */
const loadedSummary = computed(() => {
    let files = 0
    let bytes = 0
    let sources = 0

    for (const attachment of attachments.value) {
        const detection = detections.value.find(d => d.source === attachment.source)
        const items = detection?.items ?? []
        const loaded = attachment.items && attachment.items.length > 0
            ? items.filter(i => attachment.items!.includes(i.id))
            : items.filter(i => i.kind === "file")
        sources++
        files += loaded.length
        for (const item of loaded) {
            bytes += item.size || 0
        }
    }

    return { files, bytes, sources, records: store.bufferStats?.records ?? 0 }
})

const stopping = ref(false)

/** Reopens the columns step for the current load: the loaded files are the
 *  sample scope and the current layout is the proposal. */
const editColumns = async () => {
    const scope: Array<{ source: string, item: SourceItem }> = []
    let bytes = 0
    for (const attachment of attachments.value) {
        const detection = detections.value.find(d => d.source === attachment.source)
        const items = detection?.items ?? []
        const loaded = attachment.items && attachment.items.length > 0
            ? items.filter(i => attachment.items!.includes(i.id))
            : items.filter(i => i.kind === "file")
        for (const item of loaded) {
            if (item.kind !== "file") {
                continue
            }
            scope.push({ source: attachment.source, item })
            bytes += item.size || 0
        }
    }
    editing.value = true
    const items: Record<string, string[]> = {}
    for (const attachment of attachments.value) {
        if (attachment.items && attachment.items.length > 0) {
            items[attachment.source] = [...attachment.items]
        }
    }
    pendingLoad.value = {
        sources: attachments.value.map(a => a.source),
        items: Object.keys(items).length > 0 ? items : undefined,
        follow: followNew.value,
        fileCount: scope.length,
        bytes,
        scope,
    }
    await openWizard()
}

/** Stops following new lines: every attached source detaches; the buffer
 *  keeps what it holds until the next load replaces it. */
const stopAll = async () => {
    stopping.value = true
    for (const attachment of attachments.value) {
        await client.sourcesDetach(store.getPassword(), attachment.source)
    }
    stopping.value = false
    await refresh()
    notice.value = "Stopped following new lines. The records stay in the buffer until the next load."
}

const readingLabel = (source: string): string => {
    const attachment = attachmentFor(source)
    if (!attachment) {
        return ""
    }
    const total = attachment.total_lines ?? 0
    const lines = attachment.lines.toLocaleString()

    if (attachment.done) {
        // a snapshot that finished: the counts are final
        return `loaded ${lines} lines`
    }
    if (total > 0 && attachment.lines < total) {
        return `loading, ${lines} of ${total.toLocaleString()} lines`
    }
    if (attachment.follow === false) {
        // a snapshot still draining a file that grew while it loaded: no
        // denominator is honest here
        return `loading, ${lines} lines`
    }
    return `reading, ${lines} lines`
}

/** How far along a load is (null when the total is unknown). */
const loadingPercent = (source: string): number | null => {
    const attachment = attachmentFor(source)
    const total = attachment?.total_lines ?? 0
    if (!attachment || attachment.done || total <= 0 || attachment.lines >= total) {
        return null
    }
    return Math.min(100, Math.round((attachment.lines / total) * 100))
}

const loadedItemsLabel = (source: string): string => {
    const items = attachmentFor(source)?.items
    return items && items.length > 0 ? `${items.length} item(s)` : ""
}

// ---- actions ------------------------------------------------------------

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

    // a refresh can make the selection stale: keep only items that still exist
    // and whole sources that are still attachable
    const kept: Record<string, string[]> = {}
    for (const detection of detections.value) {
        const ids = checkedItems(detection.source)
        if (ids.length === 0) {
            continue
        }
        const known = new Set(itemsFor(detection).map(item => item.id))
        // an item the attachment now lists is loaded and no longer pickable
        const fresh = ids.filter(id => known.has(id) && !itemLoaded(detection.source, id))
        if (fresh.length > 0) {
            kept[detection.source] = fresh
        }
    }
    selectedItems.value = kept
    selectedWhole.value = selectedWhole.value.filter(source =>
        detections.value.some(d => d.source === source && attachableWhole(d)) && !isReading(source))
}

const attach = async (sources: string[], items?: Record<string, string[]>, reset = false, follow = followNew.value) => {
    if (sources.length === 0) {
        return
    }

    attaching.value = true
    error.value = ""
    notice.value = ""
    attachErrors.value = {}

    const res = await client.sourcesAttach(store.getPassword(), sources, items, follow, reset)

    attaching.value = false

    if (res.status !== 200) {
        error.value = readError(res, "Could not read the selected sources")
        return
    }

    const results = (res.json?.results || []) as { source: string, attached?: SourceAttachment, error?: string }[]

    const asked = items ? Object.values(items).reduce((sum, ids) => sum + ids.length, 0) : sources.length

    selectedItems.value = {}
    selectedWhole.value = []
    await refresh()

    // one bad source fails alone: keep its error next to its row
    const failed = results.filter(r => r.error)
    attachErrors.value = Object.fromEntries(failed.map(r => [r.source, r.error!]))

    const attached = results.filter(r => r.attached && !r.error)

    // picking new items of an attached source is the common mistake: the
    // backend answers "already attached", and the fix is to stop first
    const alreadyAttached = failed.some(r => (r.error || "").includes("already attached"))

    if (attached.length > 0) {
        notice.value = `Loading ${asked} item(s) into the buffer. Close this window to browse the logs.` +
            (alreadyAttached ? " Stop the source first to change its files." : "")
        // the whole point of picking sources is seeing their logs, so start
        // receiving instead of leaving the table paused
        if (store.receiveStatus !== "following") {
            await store.changeReceiveStatus("following")
        }
    } else if (alreadyAttached) {
        notice.value = "Stop the source first to change its files."
    }
}

// "Load logs": checked items grouped by source; checked whole sources go
// without an items entry and attach as a whole.
/** A load always goes through the columns step: the pick is remembered and
 *  the wizard samples its files. */
const startLoad = (sources: string[], items?: Record<string, string[]>) => {
    if (sources.length === 0) {
        return
    }

    const scope: Array<{ source: string, item: SourceItem }> = []
    for (const detection of detections.value) {
        if (!sources.includes(detection.source)) {
            continue
        }
        for (const item of itemsFor(detection)) {
            if (item.kind !== "file") {
                continue
            }
            if (items && !(items[detection.source] ?? []).includes(item.id)) {
                continue
            }
            scope.push({ source: detection.source, item })
        }
    }

    editing.value = false
    pendingLoad.value = {
        sources,
        items: items && Object.keys(items).length > 0 ? items : undefined,
        follow: followNew.value,
        fileCount: scope.length,
        bytes: scope.reduce((sum, entry) => sum + (entry.item.size || 0), 0),
        scope,
    }

    void openWizard()
}

const attachSelected = () => {
    const sources: string[] = []
    const items: Record<string, string[]> = {}

    for (const detection of detections.value) {
        const ids = checkedItems(detection.source).filter(id => !itemLoaded(detection.source, id))
        if (ids.length > 0) {
            sources.push(detection.source)
            items[detection.source] = ids
        } else if (selectedWhole.value.includes(detection.source) && !isReading(detection.source)) {
            sources.push(detection.source)
        }
    }

    startLoad(sources, Object.keys(items).length > 0 ? items : undefined)
}

const attachAllReadable = () => startLoad(readable.value.map(d => d.source))

const detach = async (source: string) => {
    error.value = ""
    notice.value = ""

    const res = await client.sourcesDetach(store.getPassword(), source)

    if (res.status !== 200) {
        error.value = readError(res, `Could not stop reading ${source}`)
        return
    }

    notice.value = `Stopped reading ${source}. Its lines are removed from the buffer.`
    await refresh()
}

onMounted(() => {
    void refresh()
    poll = setInterval(() => void refresh(), 1500)
})
</script>

<template>
    <div class="sources-picker">
        <h3>
            Log sources
            <Info v-tooltip="pickerTooltip" />
        </h3>

        <div class="loaded-summary" v-if="readingCount > 0">
            <div class="loaded-summary-line">
                <span class="loaded-dot">●</span>
                Loaded {{ loadedSummary.files }} {{ loadedSummary.files === 1 ? "file" : "files" }} ·
                {{ formatSize(loadedSummary.bytes) }} ·
                {{ loadedSummary.records.toLocaleString() }} {{ loadedSummary.records === 1 ? "record" : "records" }}
                <span class="muted" v-if="loadedSummary.sources !== loadedSummary.files">
                    · {{ loadedSummary.sources }} {{ loadedSummary.sources === 1 ? "source" : "sources" }}
                </span>
            </div>
            <span class="loaded-summary-actions">
                <button class="btn-sm" @click="editColumns">Edit columns</button>
                <button class="btn-sm" @click="stopAll" :disabled="stopping">
                    {{ stopping ? "Stopping…" : "Stop following new lines" }}
                </button>
            </span>
        </div>
        <p class="hint" v-else-if="!unavailable">
            Pick the sources — and the files or services under them — to load into Logdy's buffer.
        </p>

        <div class="toolbar">
            <input class="input grow" v-model="filter" placeholder="Filter by name or description" />
            <button @click="refresh" :disabled="loading" v-tooltip="'Detect the log sources again'">Refresh</button>
            <button @click="attachSelected" :disabled="selectionCount === 0 || attaching">
                {{ attaching ? "Starting…" : `Load logs (${selectionCount})` }}
            </button>
            <label class="follow-toggle"
                v-tooltip="'Uncheck to load the files once and stop — a snapshot without following new lines'">
                <input type="checkbox" v-model="followNew" /> keep following
            </label>
            <button @click="attachAllReadable" :disabled="readable.length === 0 || attaching"
                v-tooltip="'Load every readable source whole, without picking items'">Attach all readable</button>
        </div>

        <div class="buffer-panel">
            <span class="buffer-panel-title">Buffer</span>
            <div class="buffer-row">
            <span class="buffer-row-label"
                v-tooltip="'How many records the buffer may hold in memory — bigger files load further back into it'">Buffer
                size</span>
            <select class="input buffer-select" v-model="bufferChoice">
                <option value="100000">100,000 records</option>
                <option value="250000">250,000 records</option>
                <option value="500000">500,000 records</option>
                <option value="1000000">1,000,000 records</option>
                <option value="custom">custom…</option>
            </select>
            <input v-if="bufferChoice === 'custom'" class="input buffer-custom" type="number" min="1000" step="1000"
                v-model="bufferCustom" placeholder="records" />
            <button class="btn-sm" @click="applyBuffer" :disabled="applyingBuffer || bufferRecords <= 0">
                {{ applyingBuffer ? "Applying…" : "Apply" }}
            </button>
            <span class="buffer-note" v-if="bufferNote">{{ bufferNote }}</span>
            <span class="buffer-note muted" v-else-if="store.bufferStats">
                now: {{ store.bufferStats.records.toLocaleString() }} of
                {{ store.bufferStats.records_limit.toLocaleString() }}
            </span>
            </div>
        </div>

        <div class="err" v-if="error">{{ error }}</div>
        <div class="notice" v-if="notice">{{ notice }}</div>

        <p class="hint" v-if="unavailable">
            Run <code>logdy service</code> to detect and stream this host's log sources.
        </p>

        <div class="sources-loading" v-if="attaching || loadProgress.loading">
            <div class="scan-progress-track">
                <div class="scan-progress-fill" :style="{ width: loadProgress.percent + '%' }"></div>
            </div>
            <span class="scan-status">Loading sources… {{ loadProgress.lines.toLocaleString() }}<template
                    v-if="loadProgress.total > 0"> of {{ loadProgress.total.toLocaleString() }}</template> lines</span>
        </div>
        <div class="sources-loading" v-else-if="loadProgress.lines > 0">
            <span class="scan-status">Loaded {{ loadProgress.lines.toLocaleString() }} lines</span>
        </div>

        <div class="table-scroll" v-if="filtered.length > 0">
            <table>
                <thead>
                    <tr>
                        <th></th>
                        <th>Source</th>
                        <th>Status</th>
                        <th>Items</th>
                        <th>Reading</th>
                        <th></th>
                    </tr>
                </thead>
                <tbody>
                    <template v-for="detection in filtered" :key="detection.source">
                        <tr class="source-row" :class="{ present: detection.matched }" :data-source="detection.source">
                            <td>
                                <input v-if="loadable(detection)" type="checkbox" :id="'source-' + detection.source"
                                    :checked="sourceChecked(detection)" :indeterminate.prop="sourceIndeterminate(detection)"
                                    :disabled="sourceSelectionDisabled(detection)"
                                    @change="toggleSource(detection)" />
                            </td>
                            <td>
                                <button v-if="itemsFor(detection).length > 0" class="chevron"
                                    :title="isExpanded(detection.source) ? 'Hide the list' : 'Show what can be loaded'"
                                    @click="toggleExpanded(detection.source)">
                                    {{ isExpanded(detection.source) ? '▾' : '▸' }}
                                </button>
                                <label :for="'source-' + detection.source">{{ detection.source }}</label>
                                <div class="muted desc">{{ detection.description }}</div>
                                <div class="err inline" v-if="attachErrors[detection.source]">{{ attachErrors[detection.source] }}
                                </div>
                            </td>
                            <td>
                                <span class="status" :class="statusClass(detection)">{{ statusLabel(detection) }}</span>
                                <div class="hint-inline" v-if="detection.hint">{{ detection.hint }}</div>
                            </td>
                            <td>
                                <template v-if="itemsFor(detection).length > 0">
                                    <button class="link" @click="toggleExpanded(detection.source)">
                                        {{ itemCountLabel(detection) }} {{ isExpanded(detection.source) ? '▾' : '▸' }}
                                    </button>
                                </template>
                                <span class="muted" v-else>–</span>
                            </td>
                            <td>
                                <span v-if="isReading(detection.source)" class="reading">● {{ readingLabel(detection.source)
                                    }}</span>
                                <div class="attach-progress" v-if="loadingPercent(detection.source) !== null">
                                    <div class="attach-progress-fill"
                                        :style="{ width: loadingPercent(detection.source) + '%' }"></div>
                                </div>
                                <div class="muted read-type" v-if="isReading(detection.source)">{{
                                    attachmentFor(detection.source)?.read_type }}
                                    <span v-if="loadedItemsLabel(detection.source)"> · {{
                                        loadedItemsLabel(detection.source) }}</span>
                                </div>
                                <span v-else class="muted">–</span>
                            </td>
                            <td>
                                <button v-if="isReading(detection.source)" class="btn-sm"
                                    @click="detach(detection.source)">Stop</button>
                            </td>
                        </tr>
                        <template v-if="isExpanded(detection.source)">
                        <tr v-for="item in itemsFor(detection)" :key="item.id"
                            class="item-row" :data-source="detection.source">
                            <td>
                                <input type="checkbox" :id="'item-' + detection.source + '-' + item.id"
                                    :checked="itemChecked(detection.source, item.id)"
                                    :disabled="itemLoaded(detection.source, item.id)"
                                    @change="toggleItem(detection.source, item.id)" />
                            </td>
                            <td class="item-cell">
                                <div class="item-line">
                                    <label :for="'item-' + detection.source + '-' + item.id" class="item-label"
                                        :title="itemTitle(item)">{{ item.label }}</label>
                                    <span v-if="item.kind === 'unit'" class="tag">service</span>
                                </div>
                                <div v-if="itemMeta(item) || itemDir(item)" class="muted item-dir"
                                    :title="itemTitle(item)">{{ itemDir(item) ? itemDir(item) + (itemMeta(item) ? ' · ' : '') : '' }}{{ itemMeta(item) }}</div>
                            </td>
                            <td></td>
                            <td></td>
                            <td>
                                <span v-if="itemLoaded(detection.source, item.id)" class="reading">● reading</span>
                            </td>
                            <td></td>
                        </tr>
                        </template>
                    </template>
                </tbody>
            </table>
        </div>

        <p class="hint" v-else-if="!loading && loaded && !unavailable">
            No log sources found on this host.
        </p>
        <p class="hint" v-else-if="loading">Detecting log sources…</p>
    </div>

        <div class="wizard-pane" v-if="wizardOpen">
            <div class="wizard-head">
                <button class="link" @click="closeWizard">← Back</button>
                <h4>Step 2 of 2 · Columns</h4>
                <span class="muted" v-if="wizardSamples.length > 0">
                    sampled {{ wizardSamples.length }} file(s) · {{ wizardFields.length }} fields
                </span>
            </div>

            <div class="wizard-modes">
                <button :class="{ active: wizardMode === 'fields' }" @click="wizardMode = 'fields'">Fields</button>
                <button :class="{ active: wizardMode === 'mapping' }" @click="wizardMode = 'mapping'">JSON mapping</button>
                <button :class="{ active: wizardMode === 'parser' }" @click="wizardMode = 'parser'">Parser (plain text)</button>
            </div>

            <div v-if="wizardLoading" class="muted">Reading samples from the picked files…</div>
            <div v-else-if="wizardError" class="wizard-error">{{ wizardError }}</div>

            <template v-else>
                <div class="wizard-files">
                    <span class="wizard-file" v-for="sample in wizardSamples" :key="sample.item"
                        :class="{ error: !!sample.error }" :title="sample.error || sample.item">
                        {{ sample.label }}<template v-if="!sample.error"> · {{ sample.lines.length }} lines</template>
                    </span>
                </div>

                <template v-if="wizardMode === 'parser'">
                    <div class="wizard-mapping-hint muted">
                        One function per line: it receives the raw line and returns the fields.
                        The raw line is always a column; the timestamp is required.
                    </div>
                    <textarea class="input wizard-mapping" v-model="parserCode" rows="10" spellcheck="false"></textarea>
                    <div class="wizard-error" v-if="parserError">{{ parserError }}</div>
                    <button class="btn-sm" @click="runParser">Run on the sampled lines</button>
                </template>

                <template v-if="wizardMode !== 'mapping'">
                    <input class="input wizard-filter" v-model="wizardFilter" placeholder="Filter fields by name" />
                    <div class="wizard-fields">
                        <div class="wizard-field" v-for="field in wizardVisibleFields" :key="field.path"
                            @click="wizardSelected[field.path] = !wizardSelected[field.path]">
                            <input type="checkbox" :checked="!!wizardSelected[field.path]" />
                            <span class="wizard-path">{{ field.path }}</span>
                            <span class="tag" v-if="isPrevious(field.path)" title="Exact match of the previous layout">previous layout</span>
                            <span class="tag" v-if="isSuggested(field.path, field.kind)">suggested</span>
                            <span class="tag">{{ field.kind }}</span>
                            <span class="wizard-files-in muted" :title="field.files.join(', ')">in
                                {{ field.files.length }}/{{ wizardSamples.length }} files</span>
                            <span class="muted wizard-sample" :title="field.sample">{{ field.sample }}</span>
                        </div>
                        <div class="muted wizard-empty" v-if="wizardVisibleFields.length === 0">
                            {{ wizardFields.length === 0 ? (wizardMode === 'parser' ? "Run the parser to see its fields." : "No JSON fields in the sampled lines.") : "No fields match the filter." }}
                        </div>
                    </div>
                </template>

                <template v-else>
                    <div class="wizard-mapping-hint muted">
                        One object: column name → path, or { "from": path, "type": "string|number|bool|timestamp" }.
                        It is applied to every line.
                    </div>
                    <textarea class="input wizard-mapping" v-model="wizardMapping" rows="8" spellcheck="false"></textarea>
                    <div class="wizard-error" v-if="wizardMappingState.error">{{ wizardMappingState.error }}</div>
                </template>

                <div class="wizard-preview" v-if="wizardSpecs.length > 0">
                    <div class="wizard-preview-row wizard-preview-head">
                        <span>column</span><span>from</span><span>type</span><span>first line</span>
                    </div>
                    <div class="wizard-preview-row" v-for="spec in wizardSpecs" :key="spec.name">
                        <span class="wizard-path">{{ spec.name }}</span>
                        <span class="muted">{{ spec.from }}</span>
                        <select v-if="wizardMode === 'fields'" class="input wizard-type"
                            :value="wizardTypes[spec.from] || spec.type" @click.stop
                            @change="wizardTypes[spec.from] = ($event.target as HTMLSelectElement).value">
                            <option>string</option>
                            <option>number</option>
                            <option>bool</option>
                            <option>timestamp</option>
                        </select>
                        <span v-else class="tag">{{ spec.type }}</span>
                        <span class="muted">{{ wizardPreview(spec) }}</span>
                    </div>
                </div>

                <div class="wizard-foot">
                    <button :disabled="!loadReady" @click="applyWizard">
                        <template v-if="loadReady">{{ loadLabel }}</template>
                        <template v-else>Pick a timestamp column</template>
                    </button>
                    <span class="muted" v-if="timestampSpec">⏱ {{ timestampSpec.from }} ·
                        the load replaces the buffer, columns apply at ingest</span>
                    <span class="muted" v-else>the timestamp column is required — the chart is built on it</span>
                </div>
            </template>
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
        border-radius: 8px;
        border: 1px solid var(--hl-bg3);
        background: var(--bg-btn);
        color: var(--font);
        font-family: inherit;
        font-size: 12px;
        min-width: 0;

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
        border-radius: 8px;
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

    // the list scrolls inside the panel: the modal stays put and only the
    // rows move
    .table-scroll {
        max-height: min(520px, 52vh);
        overflow-y: auto;
        margin-bottom: 14px;
        border: 1px solid var(--hl-bg);
        border-radius: 10px;
    }

    table {
        width: 100%;
        border-collapse: collapse;
    }

    th,
    td {
        text-align: left;
        padding: 6px 8px;
        border-bottom: 1px solid var(--hl-bg3);
        vertical-align: top;
    }

    th {
        position: sticky;
        top: 0;
        z-index: 1;
        background: var(--hl-bg);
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

    // item rows sit under their source row: indented, quieter, smaller
    tr.item-row td {
        padding-top: 3px;
        padding-bottom: 3px;
        border-bottom: 1px solid var(--hl-bg);
    }

    tr.item-row:hover {
        background: rgba(255, 255, 255, .02);
    }

    .item-cell {
        padding-left: 28px;
    }

    .item-line {
        display: flex;
        align-items: center;
        gap: 8px;
        min-width: 0;
    }

    .item-label {
        font-family: ui-monospace, Menlo, Consolas, monospace;
        font-size: 12px;
        cursor: pointer;
        white-space: nowrap;
        overflow: hidden;
        text-overflow: ellipsis;
    }

    .item-dir {
        margin-top: 1px;
        font-family: ui-monospace, Menlo, Consolas, monospace;
        font-size: 11px;
        line-height: 1.4;
        white-space: nowrap;
        overflow: hidden;
        text-overflow: ellipsis;
        max-width: 320px;
    }

    .tag {
        flex: 0 0 auto;
        font-size: 10px;
        font-weight: 600;
        letter-spacing: .04em;
        text-transform: uppercase;
        color: var(--text-muted, #bbb);
        background: var(--hl-bg2);
        border-radius: 4px;
        padding: 1px 6px;
    }

    .chevron {
        background: none;
        border: none;
        color: var(--text-muted, #bbb);
        cursor: pointer;
        padding: 0 4px 0 0;
        font-size: 11px;

        &:hover {
            color: var(--font);
        }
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

        &.absent,
        &.dim {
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
        white-space: nowrap;

        &:hover {
            text-decoration: underline;
        }
    }

    .btn-sm {
        padding: 4px 8px;
        font-size: 12px;
    }
}
</style>
