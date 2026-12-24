<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { extractCell, type ColumnType } from '../rows'
import type { Column } from '../types'

const emit = defineEmits<{
    /** The load wizard's output: the whole layout is replaced by this pick,
     *  with the optional per-line parser for plain-text sources. */
    (e: 'replace-columns', payload: {
        specs: Array<{ name: string, from: string, type: string, faceted?: boolean }>,
        parser?: string,
        raw?: boolean,
    }): void
}>()
import { client } from "../api"
import { useMainStore } from '../store'
import { SourceAttachment, SourceDetection, SourceItem } from '../types'
import Info from "./icon/Info.vue"
import Clock from "./icon/Clock.vue"
import Filter from "./icon/Filter.vue"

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
    if (previewTimer !== undefined) {
        clearTimeout(previewTimer)
        previewTimer = undefined
    }
})

// ---- the columns wizard: one flow for ALL picked files. Sample them
// together, see in which files each field appears, and turn the fields into
// declarative columns — no JavaScript per column.

type WizardField = { path: string, kind: string, sample: string }
type WizardSample = { source: string, item: string, label: string, lines: string[], fields: WizardField[], error?: string }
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

    const rank = (f: WizardMerged) => f.kind === "timestamp" ? 0 : (isSuggested(f.path, f.kind) ? 1 : 2)
    return [...byPath.values()].sort((a, b) => {
        const ra = rank(a)
        const rb = rank(b)
        if (ra !== rb) {
            return ra - rb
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

// Fields the samples never showed: a path typed by hand becomes a column like
// any other. (The JSON mapping mode could always name a path; the list should
// not be the only place a column cannot come from.)
const manualFields = ref<WizardMerged[]>([])
const manualFieldPath = ref("")

const isManualField = (path: string): boolean => manualFields.value.some(field => field.path === path)

const addManualField = () => {
    const path = manualFieldPath.value.trim()
    if (path === "") {
        return
    }
    if (!wizardFields.value.some(field => field.path === path)) {
        manualFields.value = [...manualFields.value, { path, kind: "string", sample: "", files: [] }]
    }
    wizardSelected.value = { ...wizardSelected.value, [path]: true }
    manualFieldPath.value = ""
}

const removeManualField = (path: string) => {
    manualFields.value = manualFields.value.filter(field => field.path !== path)

    const selected = { ...wizardSelected.value }
    delete selected[path]
    wizardSelected.value = selected

    const types = { ...wizardTypes.value }
    delete types[path]
    wizardTypes.value = types

    const faceted = { ...wizardFaceted.value }
    delete faceted[path]
    wizardFaceted.value = faceted
}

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
    const previousFacets = new Set<string>()
    for (const col of ((store.layout?.columns ?? []) as Array<{ from?: string, type?: string, faceted?: boolean }>)) {
        if (col.from) {
            previous.set(col.from, col.type || "string")
            if (col.faceted) {
                previousFacets.add(col.from)
            }
        }
    }

    const fields = wizardFields.value
    for (const field of fields) {
        if (previous.has(field.path)) {
            wizardSelected.value[field.path] = true
            wizardTypes.value[field.path] = previous.get(field.path)!
            if (previousFacets.has(field.path)) {
                wizardFaceted.value[field.path] = true
            }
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

/** How many lines the wizard and the preview ask for per file: the server
 *  picks them at random across the whole file, not just its head. */
const SAMPLE_LINES = 100

/** Samples the picked files: one call per source, all its files at once. */
const fetchSamples = async (
    scope: Array<{ source: string, item: SourceItem }>, lines = 20,
): Promise<WizardSample[]> => {
    const bySource = new Map<string, Array<{ source: string, item: SourceItem }>>()
    for (const entry of scope) {
        const list = bySource.get(entry.source) ?? []
        list.push(entry)
        bySource.set(entry.source, list)
    }

    const samples: WizardSample[] = []
    for (const [source, entries] of bySource) {
        const res = await client.sourcesSample(
            store.getPassword(), source, entries.map(e => e.item.id), lines)
        if (res.status !== 200 || !res.json) {
            for (const entry of entries) {
                samples.push({
                    source,
                    item: entry.item.id, label: entry.item.label,
                    lines: [], fields: [], error: readError(res, "could not read the file"),
                })
            }
            continue
        }
        for (const result of (res.json.samples as any[]) ?? []) {
            const label = entries.find(e => e.item.id === result.item)?.item.label ?? result.item
            samples.push({
                source,
                item: result.item,
                label,
                lines: (result.lines as string[]) ?? [],
                fields: (result.fields as WizardField[]) ?? [],
                error: result.error,
            })
        }
    }
    return samples
}

const openWizard = async () => {
    const scope = pendingLoad.value?.scope ?? wizardScope()
    wizardOpen.value = true
    wizardLoading.value = false
    wizardError.value = ""
    wizardSamples.value = []
    wizardSelected.value = {}
    wizardTypes.value = {}
    wizardFaceted.value = {}
    wizardMode.value = "fields"
    wizardFilter.value = ""
    parserCode.value = ""
    parserMerged.value = null
    parserError.value = ""
    parserRan.value = false
    // the raw line is its own column unless a previous layout went without it
    includeRaw.value = editing.value ? layoutHasRawColumn() : true

    if (scope.length === 0) {
        // no files to sample (push, journald units, whole-source attach):
        // the load runs with the raw columns only
        return
    }

    wizardLoading.value = true

    wizardSamples.value = await fetchSamples(scope, SAMPLE_LINES)

    wizardLoading.value = false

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

// ---- the split-pane preview (variant B): the right pane always shows the
// sampled lines — the detected fields on the sources step, the chosen columns
// on the columns step.

const previewSamples = ref<WizardSample[]>([])
const previewLoading = ref(false)
let previewSeq = 0
let previewTimer: ReturnType<typeof setTimeout> | undefined

const refreshPreview = async () => {
    const scope = wizardScope()
    const seq = ++previewSeq
    if (scope.length === 0) {
        previewSamples.value = []
        return
    }
    previewLoading.value = true
    const samples = await fetchSamples(scope, SAMPLE_LINES)
    if (seq !== previewSeq) {
        return
    }
    previewLoading.value = false
    previewSamples.value = samples
}

// the poll rewrites the selection on every tick even when nothing changed, so
// key the preview on its contents: re-fetch only when the pick really moved
const selectionKey = computed(() => JSON.stringify([selectedItems.value, selectedWhole.value]))
watch(selectionKey, () => {
    if (previewTimer !== undefined) {
        clearTimeout(previewTimer)
    }
    previewTimer = setTimeout(() => void refreshPreview(), 250)
})

/** The fields the sources preview shows: the first few detected paths,
 *  suggestions first. */
const previewFields = computed<WizardField[]>(() => {
    const fields: WizardField[] = []
    for (const sample of previewSamples.value) {
        for (const field of sample.fields) {
            if (!fields.some(f => f.path === field.path)) {
                fields.push(field)
            }
        }
    }
    const rank = (f: WizardField) => f.kind === "timestamp" ? 0 : (isSuggested(f.path, f.kind) ? 1 : 2)
    return [...fields].sort((a, b) => rank(a) - rank(b) || a.path.localeCompare(b.path)).slice(0, 4)
})

/** Every parsed line of the samples (both previews read rows like this): the
 *  preview shows the whole sample the wizard was given, not the first few. */
const parsedRows = (samples: WizardSample[]): Array<Record<string, any>> => {
    const out: Array<Record<string, any>> = []
    for (const sample of samples) {
        for (const line of sample.lines) {
            try {
                const parsed = JSON.parse(line)
                if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
                    out.push(parsed as Record<string, any>)
                }
            } catch {
                // a non-JSON line is not a previewable row
            }
        }
    }
    return out
}

const previewRows = computed(() => parsedRows(previewSamples.value))
const previewLabel = computed(() => {
    const labels = previewSamples.value.map(s => `${s.source} · ${s.label}`)
    return labels.slice(0, 2).join(", ") + (labels.length > 2 ? ` +${labels.length - 2}` : "")
})
const previewEmpty = computed(() => previewSamples.value.length === 0 || previewFields.value.length === 0)

/** Files whose sample request failed: the pane only shows those, the healthy
 *  files need no noise. */
const wizardSampleErrors = computed(() => wizardSamples.value.filter(sample => !!sample.error))

/** The hover detail of a field row: why it is suggested and which files carry it. */
const wizardFieldTitle = (field: WizardMerged): string => {
    if (isManualField(field.path)) {
        return "added by hand — not in the sampled lines"
    }

    const notes: string[] = []
    if (isSuggested(field.path, field.kind)) {
        notes.push("suggested column")
    }
    if (isPrevious(field.path)) {
        notes.push("same as the previous layout")
    }
    notes.push(`in ${field.files.length}/${wizardSamples.value.length} files: ${field.files.join(", ")}`)
    return notes.join(" · ")
}

/** "nginx + pm2" for the columns preview's hint. */
const pendingSourcesLabel = computed(() => (pendingLoad.value?.sources ?? []).join(" + "))

const previewCell = (spec: { from?: string, path?: string, type: string }, row: Record<string, any>): string => {
    const cell = extractCell({ from: spec.from ?? spec.path, type: spec.type } as Column, {
        json_content: row,
    } as any)
    return cell.error ? "–" : (cell.text ?? "")
}

/** The columns-step preview: the chosen specs against the first sampled rows. */
const wizardRows = computed(() => parsedRows(wizardSamples.value))

/** The column type a detected kind becomes. */
const wizardType = (kind: string): ColumnType =>
    kind === "timestamp" || kind === "number" || kind === "bool" ? kind : "string"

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
const wizardFields = computed<WizardMerged[]>(() => {
    const fields = wizardMode.value === "parser" ? (parserMerged.value ?? []) : wizardMerged.value
    const known = new Set(fields.map(field => field.path))
    const manual = manualFields.value.filter(field => !known.has(field.path))

    return manual.length === 0 ? fields : [...fields, ...manual]
})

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
        return `Load ${load.sources.length} source${load.sources.length === 1 ? "" : "s"}`
    }
    return `Load ${load.fileCount} file${load.fileCount === 1 ? "" : "s"}`
})

/** Whether a field also becomes a facet (the sidebar then counts its values). */
const wizardFaceted = ref<Record<string, boolean>>({})

/** The whole log line as its own column: the wizard adds it by default, and
 *  the columns step has a setting to leave it out. */
const includeRaw = ref<boolean>(true)

/** Whether the current layout already carries the raw line column. */
const layoutHasRawColumn = (): boolean =>
    ((store.layout?.columns ?? []) as Array<{ name?: string, from?: string }>)
        .some(col => col.name === "raw" && !col.from)

const toggleFacet = (path: string) => {
    const next = { ...wizardFaceted.value }
    if (next[path]) {
        delete next[path]
    } else {
        next[path] = true
        // a facet is a property of a column: ticking it also picks the column
        wizardSelected.value = { ...wizardSelected.value, [path]: true }
    }
    wizardFaceted.value = next
}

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
            faceted: !!wizardFaceted.value[f.path],
        }))
})

/** The fields the timestamp select offers: anything that can carry a date. */
const timestampCandidates = computed(() =>
    wizardFields.value.filter(f =>
        f.kind === "timestamp" || f.kind === "string" || f.kind === "number" || f.kind === "mixed"))

const setTimestamp = (path: string) => {
    const nextTypes = { ...wizardTypes.value }
    for (const field of wizardFields.value) {
        if (nextTypes[field.path] === "timestamp") {
            delete nextTypes[field.path]
        }
    }
    if (path !== "") {
        nextTypes[path] = "timestamp"
        wizardSelected.value = { ...wizardSelected.value, [path]: true }
    }
    wizardTypes.value = nextTypes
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
        raw: includeRaw.value,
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

// "Load" can mean two things: read the files once and stop (a snapshot, the
// default — a one-off look at what is on disk), or keep following new lines.
const followNew = ref(false)

// The buffer budget is a runtime setting: what the process may hold in
// memory decides how much of a big file stays loaded.
// one million records is the default budget; the select mirrors that
const bufferChoice = ref<string>("1000000")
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
        lines.push(`modified: ${new Date(item.modified).toLocaleString()} (${formatAgo(item.modified)})`)
    }
    if (item.created && item.created > 0) {
        lines.push(`created: ${new Date(item.created).toLocaleString()}`)
    }
    return lines.join("\n")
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

/** The chevron is the affordance, the whole row is the target: a click
 *  anywhere on a source expands its files. Sources with nothing to list
 *  (a push or journald unit) do nothing. */
const toggleRow = (detection: SourceDetection) => {
    if (itemsFor(detection).length > 0) {
        toggleExpanded(detection.source)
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
/** What the current pick weighs, for the sources-step summary. */
const selectedSummary = computed(() => {
    let files = 0
    let bytes = 0
    for (const detection of detections.value) {
        const whole = selectedWhole.value.includes(detection.source)
        for (const item of itemsFor(detection)) {
            if (!(whole || checkedItems(detection.source).includes(item.id))) {
                continue
            }
            if (itemLoaded(detection.source, item.id) || item.kind !== "file") {
                continue
            }
            files++
            bytes += item.size || 0
        }
    }
    return { files, bytes }
})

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

/** "N files" / "N services" for the item count badge. */
const itemCountLabel = (detection: SourceDetection): string => {
    const items = itemsFor(detection)
    const unit = items.some(item => item.kind === "unit") ? "service" : "file"
    return `${items.length} ${unit}${items.length === 1 ? "" : "s"}`
}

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

const resettingBuffer = ref(false)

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

/** Empties the buffer and detaches every source, so the next load starts
 *  from scratch. */
const resetBuffer = async () => {
    resettingBuffer.value = true
    error.value = ""
    notice.value = ""
    const res = await client.bufferReset(store.getPassword())
    resettingBuffer.value = false
    if (res.status !== 200) {
        error.value = readError(res, "Could not reset the buffer")
        return
    }
    selectedItems.value = {}
    selectedWhole.value = []
    await refresh()
    notice.value = "Buffer reset. The sources are detached and the records are gone."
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

// The last N lines of each existing file (0 = the whole file). A big rotated
// log can be loaded from its recent end instead of from the first byte.
const tailLines = ref<number>(0)

const attach = async (sources: string[], items?: Record<string, string[]>, reset = false, follow = followNew.value) => {
    if (sources.length === 0) {
        return
    }

    attaching.value = true
    error.value = ""
    notice.value = ""
    attachErrors.value = {}

    const res = await client.sourcesAttach(store.getPassword(), sources, items, follow, reset, tailLines.value)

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

/** The columns step needs something to configure: a fresh pick, a pending
 *  load, or the current load (whose columns can be edited after the fact). */
const columnsTabDisabled = computed(() =>
    wizardOpen.value ||
    (selectionCount.value === 0 && readingCount.value === 0 && !pendingLoad.value))

const openColumns = () => {
    if (selectionCount.value > 0) {
        attachSelected()
        return
    }
    if (readingCount.value > 0) {
        void editColumns()
        return
    }
    if (pendingLoad.value) {
        void openWizard()
    }
}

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

onMounted(async () => {
    await refresh()
    if (store.sourcesOpenColumns) {
        store.sourcesOpenColumns = false
        openColumns()
    }
    poll = setInterval(() => void refresh(), 1500)
})
</script>

<template>
    <div class="sources-picker">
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
                <button class="btn-sm btn-danger" @click="resetBuffer" :disabled="resettingBuffer">
                    {{ resettingBuffer ? "Resetting…" : "Reset buffer" }}
                </button>
            </span>
        </div>

        <header class="ls-head">
            <div class="ls-title">
                <h3>Load logs <Info v-tooltip="pickerTooltip" /></h3>
                <div class="ls-tabs">
                    <button class="ls-tab" :class="{ on: !wizardOpen }" @click="closeWizard">
                        <span class="n">1</span> Sources
                    </button>
                    <button class="ls-tab" :class="{ on: wizardOpen }"
                        :disabled="columnsTabDisabled" @click="openColumns">
                        <span class="n">2</span> Columns
                    </button>
                </div>
            </div>
            <span class="ls-hint">
                {{ wizardOpen ? "Pick columns on the left, preview on the right" : "Pick sources on the left, preview on the right" }}
            </span>
        </header>

        <div class="ls-body">
            <section class="ls-left" v-if="!wizardOpen">
                <div class="pane-title">
                    <span class="t">Sources</span>
                    <span class="hint">{{ readable.length }} readable</span>
                </div>

                <div class="ls-search">
                    <svg class="ls-search-icon" width="14" height="14" viewBox="0 0 16 16" fill="none"
                        stroke="currentColor" stroke-width="1.6" stroke-linecap="round" aria-hidden="true">
                        <circle cx="7" cy="7" r="4.4" />
                        <path d="M10.4 10.4 14 14" />
                    </svg>
                    <input class="input grow" v-model="filter" placeholder="Search sources and files" />
                </div>

                <p class="hint" v-if="unavailable">
                    Run <code>logdy service</code> to detect and stream this host's log sources.
                </p>
                <p class="hint" v-else-if="!loading && loaded && filtered.length === 0">
                    No log sources found on this host.
                </p>
                <p class="hint" v-else-if="loading && filtered.length === 0">Detecting log sources…</p>

                <div class="source-list" v-if="filtered.length > 0">
                    <div v-for="detection in filtered" :key="detection.source" class="ls-src">
                        <div class="source-row" :data-source="detection.source"
                            :class="{ present: detection.matched, off: !detection.matched || !detection.readable,
                                expandable: itemsFor(detection).length > 0 }"
                            :title="statusLabel(detection)" @click="toggleRow(detection)">
                            <input v-if="loadable(detection)" type="checkbox" :id="'source-' + detection.source"
                                :aria-label="'Load ' + detection.source"
                                :checked="sourceChecked(detection)" :indeterminate.prop="sourceIndeterminate(detection)"
                                :disabled="sourceSelectionDisabled(detection)" @click.stop
                                @change="toggleSource(detection)" />
                            <span v-else class="cbx-empty" aria-hidden="true"></span>
                            <button v-if="itemsFor(detection).length > 0" class="chevron"
                                :title="isExpanded(detection.source) ? 'Hide the list' : 'Show what can be loaded'"
                                @click.stop="toggleExpanded(detection.source)">
                                {{ isExpanded(detection.source) ? '▾' : '▸' }}
                            </button>
                            <span v-else class="chevron"></span>
                            <div class="ls-src-name">
                                <span class="nm">{{ detection.source }}</span>
                                <div class="muted desc">
                                    {{ detection.description }}
                                    <span class="hint-inline" v-if="detection.hint">· {{ detection.hint }}</span>
                                </div>
                                <div class="err inline" v-if="attachErrors[detection.source]">
                                    {{ attachErrors[detection.source] }}
                                </div>
                            </div>
                            <span class="cnt muted">{{ itemsFor(detection).length > 0 ? itemCountLabel(detection) : "–" }}</span>
                        </div>
                        <template v-if="isExpanded(detection.source)">
                            <div v-for="item in itemsFor(detection)" :key="item.id" class="item-row"
                                :data-source="detection.source" :class="{ on: itemChecked(detection.source, item.id) }">
                                <input type="checkbox" :id="'item-' + detection.source + '-' + item.id"
                                    :checked="itemChecked(detection.source, item.id)"
                                    :disabled="itemLoaded(detection.source, item.id)"
                                    @change="toggleItem(detection.source, item.id)" />
                                <label :for="'item-' + detection.source + '-' + item.id" class="item-label"
                                    :title="itemTitle(item)">{{ item.label }}</label>
                                <span class="muted sz">{{ item.kind === "unit" ? "service" : formatSize(item.size) }}</span>
                                <span v-if="itemLoaded(detection.source, item.id)" class="reading">● reading</span>
                            </div>
                        </template>
                        <div class="ls-reading" v-if="isReading(detection.source)">
                            <span class="reading">● {{ readingLabel(detection.source) }}</span>
                            <div class="attach-progress" v-if="loadingPercent(detection.source) !== null">
                                <div class="attach-progress-fill"
                                    :style="{ width: loadingPercent(detection.source) + '%' }"></div>
                            </div>
                            <span class="muted read-type">{{ attachmentFor(detection.source)?.read_type }}
                                <span v-if="loadedItemsLabel(detection.source)"> · {{ loadedItemsLabel(detection.source) }}</span>
                            </span>
                            <button class="btn-sm" @click="detach(detection.source)">Stop</button>
                        </div>
                    </div>
                </div>

                <div class="ls-buffer buffer-panel">
                    <span class="buffer-panel-title">Buffer</span>
                    <div class="buffer-row">
                        <span class="buffer-row-label"
                            v-tooltip="'How many records the buffer may hold in memory — bigger files load further back into it'">Buffer size</span>
                        <select class="input buffer-select" v-model="bufferChoice">
                            <option value="100000">100,000 records</option>
                            <option value="250000">250,000 records</option>
                            <option value="500000">500,000 records</option>
                            <option value="1000000">1,000,000 records</option>
                            <option value="custom">custom…</option>
                        </select>
                        <input v-if="bufferChoice === 'custom'" class="input buffer-custom" type="number" min="1000"
                            step="1000" v-model="bufferCustom" placeholder="records" />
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
            </section>

            <section class="ls-left wizard-pane" v-else>
                <div class="pane-title">
                    <span class="t">Columns</span>
                    <span class="hint" v-if="wizardSamples.length > 0">{{ wizardFields.length }} fields</span>
                </div>

                <div class="wizard-modes">
                    <button :class="{ active: wizardMode === 'fields' }" @click="wizardMode = 'fields'">Fields</button>
                    <button :class="{ active: wizardMode === 'mapping' }" @click="wizardMode = 'mapping'">JSON mapping</button>
                    <button :class="{ active: wizardMode === 'parser' }" @click="wizardMode = 'parser'">Parser (plain text)</button>
                </div>

                <div v-if="wizardLoading" class="muted">Reading samples from the picked files…</div>
                <div v-else-if="wizardError" class="wizard-error">{{ wizardError }}</div>

                <template v-else>
                    <div class="ls-ts">
                        <span class="lbl"><Clock class="ic" width="13" height="13" /> Timestamp</span>
                        <select class="input" :value="timestampSpec?.from ?? ''" @change="setTimestamp(($event.target as HTMLSelectElement).value)">
                            <option value="">pick a timestamp field…</option>
                            <option v-for="field in timestampCandidates" :key="field.path" :value="field.path">
                                {{ field.path }} — {{ field.sample }}
                            </option>
                        </select>
                    </div>

                    <label class="ls-raw"
                        v-tooltip="'The whole log line as its own column — turn it off to keep only the columns you pick'">
                        <input type="checkbox" v-model="includeRaw" />
                        keep the raw line column
                    </label>

                    <div class="wizard-files" v-if="wizardSampleErrors.length > 0">
                        <span class="wizard-file error" v-for="sample in wizardSampleErrors" :key="sample.item"
                            :title="sample.error">
                            {{ sample.label }} — {{ sample.error }}
                        </span>
                    </div>

                    <template v-if="wizardMode === 'parser'">
                        <div class="wizard-mapping-hint muted">
                            One function per line: it receives the raw line and returns the fields.
                            The timestamp is required.
                        </div>
                        <textarea class="input wizard-mapping" v-model="parserCode" rows="8" spellcheck="false"></textarea>
                        <div class="wizard-error" v-if="parserError">{{ parserError }}</div>
                        <button class="btn-sm" @click="runParser">Run on the sampled lines</button>
                    </template>

                    <template v-if="wizardMode !== 'mapping'">
                        <input class="input wizard-filter" v-model="wizardFilter" placeholder="Filter fields by name" />
                        <div class="wizard-add">
                            <input class="input wizard-add-input" v-model="manualFieldPath"
                                placeholder="Add a field that is not in the list — e.g. data.price"
                                @keyup.enter="addManualField" />
                            <button type="button" class="btn-sm" :disabled="manualFieldPath.trim() === ''"
                                @click="addManualField">Add field</button>
                        </div>
                        <div class="wizard-fields">
                            <div class="wizard-field" v-for="field in wizardVisibleFields" :key="field.path"
                                @click="wizardSelected[field.path] = !wizardSelected[field.path]">
                                <input type="checkbox" :checked="!!wizardSelected[field.path]" />
                                <span class="wizard-path" :title="wizardFieldTitle(field)">{{ field.path }}</span>
                                <span v-if="isManualField(field.path)" class="tag wizard-manual"
                                    title="Added by hand: the sampled lines do not carry this path">by hand</span>
                                <span v-else class="muted wizard-sample" :title="field.sample">{{ field.sample }}</span>
                                <button type="button" class="wizard-facet" :class="{ on: !!wizardFaceted[field.path] }"
                                    :aria-pressed="!!wizardFaceted[field.path]"
                                    :title="wizardFaceted[field.path] ? 'Faceted column — click to stop' : 'Use this column as a facet'"
                                    v-tooltip="wizardFaceted[field.path] ? 'Faceted column — the sidebar counts its values' : 'Use this column as a facet'"
                                    @click.stop="toggleFacet(field.path)">
                                    <Filter width="12" height="12" />
                                </button>
                                <select v-if="wizardMode === 'fields'" class="input wizard-type"
                                    :value="wizardTypes[field.path] || wizardType(field.kind)"
                                    @click.stop @change="wizardTypes[field.path] = ($event.target as HTMLSelectElement).value">
                                    <option>string</option>
                                    <option>number</option>
                                    <option>bool</option>
                                    <option>timestamp</option>
                                </select>
                                <span v-else class="tag">{{ wizardTypes[field.path] || wizardType(field.kind) }}</span>
                                <button v-if="isManualField(field.path)" type="button" class="wizard-remove"
                                    title="Remove the added field" aria-label="Remove the added field"
                                    @click.stop="removeManualField(field.path)">×</button>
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
                        <textarea class="input wizard-mapping" v-model="wizardMapping" rows="7" spellcheck="false"></textarea>
                        <div class="wizard-error" v-if="wizardMappingState.error">{{ wizardMappingState.error }}</div>
                    </template>
                </template>
            </section>

            <section class="ls-right">
                <div class="pane-title">
                    <span class="t">Preview</span>
                    <span class="hint" v-if="wizardOpen">
                        {{ wizardSpecs.length }} selected {{ wizardSpecs.length === 1 ? "column" : "columns" }}<template
                            v-if="pendingSourcesLabel"> · {{ pendingSourcesLabel }}</template>
                    </span>
                    <span class="hint" v-else>{{ previewLabel }}</span>
                </div>

                <div class="ls-preview">
                    <template v-if="!wizardOpen">
                        <table class="ls-pv" v-if="!previewEmpty">
                            <thead>
                                <tr><th v-for="field in previewFields" :key="field.path">{{ field.path }}</th></tr>
                            </thead>
                            <tbody>
                                <tr v-for="(row, i) in previewRows" :key="i">
                                    <td v-for="field in previewFields" :key="field.path">
                                        {{ previewCell({ from: field.path, type: wizardType(field.kind) }, row) }}
                                    </td>
                                </tr>
                            </tbody>
                        </table>
                        <div class="ls-empty" v-else-if="selectionCount === 0">
                            Pick a source on the left to see its lines.
                        </div>
                        <div class="ls-empty" v-else-if="!previewLoading">
                            No JSON fields in these files — continue to columns to map them or add a parser.
                        </div>
                    </template>
                    <template v-else>
                        <table class="ls-pv" v-if="wizardSpecs.length > 0">
                            <thead>
                                <tr><th v-for="spec in wizardSpecs" :key="spec.name">{{ spec.name }}</th></tr>
                            </thead>
                            <tbody>
                                <tr v-for="(row, i) in wizardRows" :key="i">
                                    <td v-for="spec in wizardSpecs" :key="spec.name">
                                        {{ previewCell(spec, row) }}
                                    </td>
                                </tr>
                                <tr v-if="wizardRows.length === 0">
                                    <td class="muted">No sampled lines to preview.</td>
                                </tr>
                            </tbody>
                        </table>
                        <div class="ls-empty" v-else>
                            Pick columns on the left to preview the resulting table.
                        </div>
                    </template>
                </div>
                <div class="ls-note">
                    Sampled from random lines across the selected files —
                    showing {{ (wizardOpen ? wizardRows.length : previewRows.length).toLocaleString() }} sampled
                    {{ (wizardOpen ? wizardRows.length : previewRows.length) === 1 ? "line" : "lines" }}.
                    Columns apply at ingest — the load replaces the buffer.
                </div>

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
            </section>
        </div>

        <div class="err" v-if="error">{{ error }}</div>
        <div class="notice" v-if="notice">{{ notice }}</div>

        <footer class="ls-foot">
            <div class="summary">
                <template v-if="!wizardOpen">
                    <template v-if="selectionCount > 0 && selectedSummary.files > 0">
                        <span><b>{{ selectedSummary.files }}</b> {{ selectedSummary.files === 1 ? "file" : "files" }} selected</span>
                        <span>·</span>
                        <span><b>{{ formatSize(selectedSummary.bytes) }}</b></span>
                    </template>
                    <span v-else-if="selectionCount > 0"><b>{{ selectionCount }}</b> picked</span>
                    <span v-else>Pick the sources — and the files or services under them — to load into Logdy's buffer.</span>
                </template>
                <template v-else>
                    <span v-if="pendingLoad">
                        <b>{{ pendingLoad.fileCount }}</b> {{ pendingLoad.fileCount === 1 ? "file" : "files" }} selected
                        · <b>{{ formatSize(pendingLoad.bytes) }}</b>
                    </span>
                    <span class="muted" v-if="timestampSpec">⏱ {{ timestampSpec.from }}</span>
                </template>
            </div>
            <div class="foot-actions">
                <label class="follow-toggle"
                    v-if="!wizardOpen"
                    v-tooltip="'Check to keep following new lines — unchecked loads the files once and stops (a snapshot)'">
                    <input type="checkbox" v-model="followNew" /> keep following
                </label>
                <label class="follow-toggle tail-lines"
                    v-if="!wizardOpen"
                    v-tooltip="'Load only the last N lines of each existing file — leave empty (0) for the whole file. New lines still follow when keep following is checked.'">
                    last <input type="number" min="0" v-model.number="tailLines" style="width: 70px" /> lines
                </label>
                <button v-if="!wizardOpen" class="ls-load" @click="attachSelected"
                    :disabled="selectionCount === 0 || attaching">
                    {{ attaching ? "Starting…" : "Next: columns →" }}
                </button>
                <template v-else>
                    <button @click="closeWizard">← Sources</button>
                    <button class="ls-load" :disabled="!loadReady" @click="applyWizard">
                        <template v-if="loadReady">{{ loadLabel }} →</template>
                        <template v-else>Pick a timestamp column</template>
                    </button>
                </template>
            </div>
        </footer>
    </div>
</template>


<style lang="scss" scoped>
// Same visual language as the docker picker and the settings drawer: the
// drawer's own text, muted labels and 1px separators. Status colours double up
// with a text label so they never carry meaning alone.
.sources-picker {
    font-size: 13px;
    color: var(--font);
    // the modal has a fixed size now: the pane layout fills it, only the lists
    // scroll
    display: flex;
    flex-direction: column;
    flex: 1;
    min-height: 0;

    .loaded-summary {
        flex: 0 0 auto;
    }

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
        border: 1px solid var(--line);
        background: var(--surface);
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
        color: var(--font);
        background: color-mix(in srgb, var(--danger) 16%, transparent);
    }

    .err.inline {
        margin: 4px 0 0;
        padding: 3px 6px;
        font-size: 11px;
    }

    .notice {
        color: var(--font);
        background: var(--ok-soft);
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
        border: 1px solid var(--line-soft);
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
        border-bottom: 1px solid var(--line-soft);
        vertical-align: top;
    }

    th {
        position: sticky;
        top: 0;
        z-index: 1;
        background: var(--panel);
        font-weight: 600;
        color: var(--text-muted, #bbb);
        font-size: 11px;
        text-transform: uppercase;
        letter-spacing: .04em;
    }

    tbody tr:hover {
        background: var(--hl-bg);
    }

    tr.present td:first-child {
        border-left: 2px solid var(--ok);
    }

    // item rows sit under their source row: indented, quieter, smaller
    tr.item-row td {
        padding-top: 3px;
        padding-bottom: 3px;
        border-bottom: 1px solid var(--hl-bg);
    }

    tr.item-row:hover {
        background: var(--hl-bg);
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

    .tag {
        flex: 0 0 auto;
        font-size: 10px;
        font-weight: 600;
        letter-spacing: .04em;
        text-transform: uppercase;
        color: var(--text-muted);
        background: var(--hl-bg);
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

    .muted {
        color: var(--text-muted, #bbb);
    }

    .read-type {
        font-size: 11px;
    }

    .reading {
        color: var(--ok);
        white-space: nowrap;
    }

    .link {
        background: none;
        border: none;
        color: var(--info-strong);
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

    // ---- split-pane load modal (sources -> columns, preview always visible) ----
    // Layout follows variant B: 1060px wide, a 43% list column, the preview
    // filling the right pane, footer summary left and the actions right.
    .ls-head {
        display: flex;
        align-items: center;
        gap: 16px;
        margin-bottom: 14px;
        padding-right: 44px;
        flex: 0 0 auto;
    }

    .ls-title {
        display: flex;
        align-items: center;
        gap: 16px;

        h3 {
            margin: 0;
            font-size: 20px;
            font-weight: 700;
            letter-spacing: -0.01em;
            display: flex;
            align-items: center;
            gap: 6px;
        }
    }

    .ls-tabs {
        display: inline-flex;
        gap: 2px;
        padding: 3px;
        border-radius: 9px;
        background: var(--hl-bg);
    }

    .ls-tab {
        display: inline-flex;
        align-items: center;
        gap: 6px;
        border: none;
        border-radius: 7px;
        background: transparent;
        padding: 5px 11px;
        font-size: 12px;
        font-weight: 600;
        color: var(--text-muted, #bbb);

        &:hover:not(:disabled) {
            color: var(--font);
        }

        &.on {
            background: var(--surface);
            color: var(--font);
            box-shadow: 0 1px 2px rgba(0, 0, 0, .12);
        }

        &:disabled {
            opacity: .5;
        }
    }

    .ls-hint {
        margin-left: auto;
        min-width: 0;
        color: var(--text-muted, #bbb);
        font-size: 12px;
        white-space: nowrap;
        overflow: hidden;
        text-overflow: ellipsis;
    }

    .ls-body {
        display: flex;
        align-items: stretch;
        gap: 20px;
        flex: 1;
        min-height: 0;
    }

    .ls-left {
        flex: 0 0 43%;
        width: 43%;
        min-width: 0;
        display: flex;
        flex-direction: column;
    }

    .ls-right {
        flex: 1;
        min-width: 0;
        display: flex;
        flex-direction: column;
        border-left: 1px solid var(--line-soft);
        padding-left: 20px;
    }

    .wizard-modes {
        margin: 0 0 8px;
    }

    .wizard-modes button {
        padding: 2px 8px;
        font-size: 11px;
    }

    .wizard-type {
        width: 100px;
        flex: 0 0 100px;
        padding: 2px 4px;
        font-size: 11px;
    }

    // the pane is now a column, not the old full-overlay view
    .wizard-pane {
        position: static;
        inset: auto;
        z-index: auto;
        background: transparent;
        padding: 0;
        overflow: visible;
        border-radius: 0;
    }

    .pane-title {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        margin: 0 0 8px;

        .t {
            font-size: 12px;
            font-weight: 700;
        }

        .hint {
            margin: 0;
            font-size: 11.5px;
        }
    }

    .ls-search {
        display: flex;
        align-items: center;
        gap: 8px;
        border: 1px solid var(--line-soft);
        border-radius: 8px;
        background: var(--surface);
        padding: 0 10px;
        margin-bottom: 8px;

        .input {
            flex: 1;
            border: 0;
            background: transparent;
            padding: 7px 0;

            &:focus {
                outline: none;
            }
        }
    }

    .ls-search-icon {
        flex: 0 0 auto;
        color: var(--text-muted, #bbb);
    }

    .source-list {
        flex: 1;
        min-height: 0;
        overflow-y: auto;
        padding-right: 4px;
    }

    .ls-src {
        border-radius: 9px;
        margin-bottom: 2px;
    }

    .source-row {
        display: flex;
        align-items: center;
        gap: 9px;
        padding: 7px 8px;
        border-radius: 8px;
        cursor: default;

        // the chevron is the affordance, the whole row is the target
        &.expandable {
            cursor: pointer;
        }

        &:hover {
            background: var(--hl-bg);
        }

        &.off {
            opacity: .55;
        }

        .cnt {
            flex: 0 0 auto;
            font-size: 11px;
            white-space: nowrap;
        }

        input[type=checkbox],
        .cbx-empty {
            flex: 0 0 15px;
            width: 15px;
            height: 15px;
            margin: 0;
        }
    }

    .cbx-empty {
        display: inline-block;
    }

    .ls-src-name {
        flex: 1;
        min-width: 0;

        .nm {
            font-weight: 600;
            font-size: 12.5px;
            cursor: pointer;
        }

        .desc {
            font-size: 11px;
            line-height: 1.4;
            max-width: none;
            margin-top: 1px;
            white-space: nowrap;
            overflow: hidden;
            text-overflow: ellipsis;
        }

        .hint-inline {
            white-space: nowrap;
        }
    }

    .item-row {
        display: flex;
        align-items: center;
        gap: 8px;
        padding: 5px 8px 5px 30px;
        border-radius: 7px;
        font-size: 12px;
        cursor: pointer;

        &:hover {
            background: var(--hl-bg);
        }

        &.on {
            background: var(--info-soft);
        }

        .sz {
            margin-left: auto;
            font-size: 10.5px;
            white-space: nowrap;
        }
    }

    .ls-reading {
        display: flex;
        align-items: center;
        gap: 8px;
        padding: 2px 8px 6px 30px;
        font-size: 11px;
        flex-wrap: wrap;
    }

    .ls-buffer {
        margin-top: 12px;
        padding-top: 10px;
        border-top: 1px solid var(--line-soft);
        font-size: 12px;
    }

    .ls-ts {
        display: flex;
        align-items: center;
        gap: 8px;
        border: 1px solid var(--info);
        background: var(--info-soft);
        border-radius: 8px;
        padding: 6px 8px;
        margin: 0 0 8px;

        .lbl {
            display: inline-flex;
            align-items: center;
            gap: 5px;
            font-size: 10.5px;
            font-weight: 700;
            letter-spacing: .04em;
            text-transform: uppercase;
            color: var(--info-strong);
            white-space: nowrap;
        }

        select.input {
            flex: 1;
            min-width: 0;
        }
    }

    .ls-raw {
        display: flex;
        align-items: center;
        gap: 6px;
        margin: 0 0 8px;
        font-size: 11.5px;
        color: var(--text-muted, #bbb);
        cursor: pointer;

        input {
            margin: 0;
        }
    }

    .wizard-fields {
        flex: 1;
        min-height: 0;
        max-height: none;
        overflow-y: auto;
        padding-right: 4px;
    }

    .wizard-field {
        gap: 8px;
        padding: 5px 6px;
        border-bottom: 0;
        border-radius: 7px;

        &:hover {
            background: var(--hl-bg);
        }
    }

    .wizard-path {
        flex: 1;
        min-width: 0;
        font-weight: 600;
        overflow: hidden;
        text-overflow: ellipsis;
        white-space: nowrap;
    }

    .wizard-sample {
        margin-left: 0;
        max-width: 130px;
    }

    .wizard-manual {
        flex: 0 0 auto;
    }

    .wizard-remove {
        flex: 0 0 auto;
        display: inline-grid;
        place-items: center;
        width: 20px;
        height: 22px;
        padding: 0;
        border: 1px solid transparent;
        border-radius: 6px;
        background: transparent;
        color: var(--text-muted, #bbb);
        font-size: 14px;
        line-height: 1;

        &:hover {
            color: var(--danger, #e5484d);
            background: var(--hl-bg);
        }
    }

    .wizard-facet {
        flex: 0 0 auto;
        display: inline-grid;
        place-items: center;
        width: 24px;
        height: 22px;
        padding: 0;
        border: 1px solid transparent;
        border-radius: 6px;
        background: transparent;
        color: var(--text-muted, #bbb);

        &:hover {
            color: var(--font);
            background: var(--hl-bg);
        }

        &.on {
            color: var(--info-strong);
            border-color: var(--info);
            background: var(--info-soft);
        }
    }

    .ls-preview {
        flex: 1;
        min-height: 240px;
        border: 1px solid var(--line-soft);
        border-radius: 10px;
        background: var(--surface);
        overflow: auto;
        font-size: 12px;
    }

    .ls-pv {
        width: 100%;
        border-collapse: collapse;
        font-family: var(--font-mono, ui-monospace, Menlo, monospace);
        font-size: 11.5px;

        th {
            position: sticky;
            top: 0;
            z-index: 1;
            text-align: left;
            font-family: inherit;
            font-size: 10px;
            font-weight: 700;
            letter-spacing: .04em;
            text-transform: uppercase;
            color: var(--text-muted, #bbb);
            padding: 7px 9px;
            border-bottom: 1px solid var(--line-soft);
            background: var(--panel);
            white-space: nowrap;
        }

        td {
            padding: 6px 9px;
            border-bottom: 1px solid var(--line-soft);
            white-space: nowrap;
            max-width: 260px;
            overflow: hidden;
            text-overflow: ellipsis;
        }

        tr:last-child td {
            border-bottom: 0;
        }
    }

    .ls-empty {
        padding: 22px 14px;
        color: var(--text-muted, #bbb);
        font-size: 12px;
        line-height: 1.5;
    }

    .ls-note {
        margin: 8px 0 0;
        color: var(--text-muted, #bbb);
        font-size: 11px;
        line-height: 1.5;
    }

    .ls-foot {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 16px;
        flex: 0 0 auto;
        border-top: 1px solid var(--line-soft);
        margin-top: 4px;
        padding: 14px 0 0;
        font-size: 12px;

        .summary {
            display: flex;
            align-items: center;
            gap: 10px;
            flex-wrap: wrap;
            min-width: 0;
            color: var(--text-muted, #bbb);

            b {
                color: var(--font);
            }
        }

        .foot-actions {
            display: flex;
            align-items: center;
            gap: 8px;
            flex: 0 0 auto;
        }
    }

    .ls-load {
        background: var(--info-strong);
        border-color: transparent;
        color: #fff;
        font-weight: 600;

        &:hover:not(:disabled) {
            background: color-mix(in srgb, var(--info-strong) 85%, #000);
            border-color: transparent;
        }
    }
}
</style>
