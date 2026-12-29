import { defineStore } from "pinia";
import { computed, ref, watch } from "vue";
import { storageApp } from "./storage";
import { FacetValues, Message, Row, TraceRow } from "./types";
import { Layout } from "./config";
import { SortPropName } from "./components/Facet.vue";
import { RecordsPage, RecordsQuery, DataSource, QueryError, Histogram, DEFAULT_SCAN, ScanStatus, BufferStats } from "./data";
import { bucketsForWidth, clampChartHeight, formatDuration } from "./timeline";
import { isDemoMode } from "./demo-mode";
import { buildRowContent } from "./rows";
import { displayShift } from "./scroll";
import { formatGroupValue, ORIGIN_GROUP } from "./origins";
import type { CopilotViewArgs, CopilotViewSnapshot } from "./copilot/types";
import moment from "moment";

export interface Notification {
    id?: string;
    timeout?: number;
    msg: string;
    type?: "info" | "error" | "warning" | "success"
}

/**
 * What a load did to the list, so a virtualised table can keep its anchor: rows
 * added or trimmed above the viewport move everything below them.
 */
export type LoadShift = {
    added: number
    addedAt: "top" | "bottom"
    dropped: number
    droppedAt: "top" | "bottom" | null
}

export interface InitSettings {
    received: boolean;
    analyticsEnabled: boolean;
    authRequired: boolean;
    apiPrefix: string;
    // configured by the backend `--ui-title` flag, if any
    uiTitle?: string;

    // this will hold a Layout JSON to load from the backend
    configStr: string;

    // set when the Logdy process already ran the layout middlewares, so the UI
    // must not run them a second time
    middlewaresApplied?: boolean;

    // set when the process can read docker container logs (`logdy docker`), so
    // the top bar shows the container picker; older backends do not send it
    dockerEnabled?: boolean;

    updateVersion: UpdateResponse
}

export interface UpdateResponse {
    checked: boolean;
    local_version: string;
    current_version: string;
    current_version_published: string;
    download_link: string;
    blog_link: string;
    excerpt: string;
}

type ReceiveStatus = "paused" | "following" | "following_cursor"


export const useMainStore = defineStore("main", () => {

    // `?demo` is what the readme documents; `?demo_mode` is the older spelling.
    // Both must work, and neither needs a value.
    const urlParams = new URLSearchParams(document.location.search)
    const demoMode = ref<boolean>(isDemoMode())
    // `?embed` is how logdy.dev puts the UI inside an iframe: the demo controls are
    // not shown, so the first thing a visitor sees is the search bar and the table.
    const embedMode = ref<boolean>(urlParams.has('embed'))

    const demoStatus = ref<"started" | "stopped">("started")
    const demoContent = ref<"json" | "string">("json")

    const breserQuery = ref<string>("")
    // syntax errors invalidate the query (the table is emptied and the message is
    // shown); evaluation errors do not, because the query is valid and some rows
    // simply could not be evaluated
    const breserQueryError = ref<string>("")
    const breserEvalError = ref<string>("")
    const datepicker = ref<{ from: number, to: number }>({ from: 0, to: 0 })

    // A virtualised table can hold a lot, but not the whole buffer in a tab. A row
    // costs about 11 KB once its cells and fields are built (measured: 5,500 rows
    // added ~54 MB of heap), so 5,000 rows keeps the window useful at roughly 50 MB.
    // Past that the far end is dropped and refetched if the user comes back.
    const MAX_ROWS = 5_000

    // How many records a page holds, and how far into the timeframe it sits. The
    // table is a window over the buffer, so both are part of the question it asks.
    const PAGE_SIZE_KEY = "logdy.pageSize"
    const PAGE_SIZES = [200, 500, 1000, 2000, 5000] as const

    const readPageSize = (): number => {
        try {
            const raw = window.localStorage.getItem(PAGE_SIZE_KEY)
            const parsed = raw ? Number(raw) : 0

            return PAGE_SIZES.includes(parsed as (typeof PAGE_SIZES)[number]) ? parsed : 500
        } catch {
            return 500
        }
    }

    const pageSize = ref<number>(readPageSize())
    const loadCursor = ref<number | null>(null)

    const confirmMsg = ref<string>("");
    const confirmShow = ref<boolean>(false);

    const status = ref<"connected" | "not connected">("not connected")
    const receiveStatus = ref<ReceiveStatus>(demoMode.value ? "following" : "paused")
    const modalShow = ref<"" | "auth" | "import" | "export-logs" | "load-logs" | "feedback" | "docker" | "sources">("")
    /** The Sources modal opened from the column-picker shortcut: start on the
     *  Columns step (the picker reads and clears it on mount). */
    const sourcesOpenColumns = ref<boolean>(false)
    const password = ref<string>("")
    const rows = ref<Row[]>([])
    const rowsIds = ref<Record<string, boolean>>({})
    // Row marks are browser-side and keyed by record id, so a page reload or
    // an incoming record does not lose which rows were starred or opened.
    const starredIds = ref<Set<string>>(new Set())
    const openedIds = ref<Set<string>>(new Set())
    const facets = ref<FacetValues>({})
    /** How many matching records the facet counts cover. */
    const facetRecords = ref<number>(0)
    // Both are remembered per browser. The keys have to be initialised before the
    // refs ask for them: a const read in its temporal dead zone throws, and the
    // storage helpers would silently fall back to their defaults.
    const GROUP_BY_KEY = "logdy.chartGroup"
    const CHART_HEIGHT_KEY = "logdy.chartHeight"

    /**
     * The facet the chart's bars are split by, or null for one series. Only one
     * facet at a time: stacked stacks are unreadable.
     */
    const groupBy = ref<string | null>(groupByStored())
    /** How tall the chart is, in pixels: the user can drag it. */
    const chartHeight = ref<number>(chartHeightStored())
    const facetsLoaded = ref<boolean>(false)
    // The table is a window the backend produced, not a buffer: rows only ever
    // hold the records of the current page.
    const BUCKET_OVERRIDE_KEY = "logdy.histogram.buckets"

    const readBucketOverride = (): number => {
        try {
            const raw = window.localStorage.getItem(BUCKET_OVERRIDE_KEY)
            return raw ? Math.max(0, Number(raw) || 0) : 0
        } catch {
            return 0
        }
    }

    const persistBucketOverride = (buckets: number) => {
        try {
            if (buckets > 0) {
                window.localStorage.setItem(BUCKET_OVERRIDE_KEY, String(buckets))
            } else {
                window.localStorage.removeItem(BUCKET_OVERRIDE_KEY)
            }
        } catch {
            // a browser that refuses storage just forgets the preference
        }
    }

    const page = ref<RecordsPage | null>(null)
    // Distribution of matching records over the whole buffer, drawn by the chart.
    const histogram = ref<Histogram | null>(null)
    // The view the histogram on screen was read for (null: the whole buffer).
    // Tells whether the chart has settled on the view the user asked for.
    const histogramView = ref<{ from: number, to: number } | null>(null)
    // The whole buffer at the width-driven bucket count, drawn by the minimap.
    // It stays put while the view zooms around, so the minimap keeps showing
    // where the current view sits in the buffer.
    const overviewHistogram = ref<Histogram | null>(null)
    // The stretch of time the chart draws, in milliseconds (null = everything).
    // Selecting a range zooms into it; zooming out keeps the selection and widens
    // the view, so the window can be moved again instead of filling the chart.
    const viewRange = ref<{ from: number, to: number } | null>(null)
    // The whole buffer's time range, learned from an unzoomed histogram. The
    // padded zoom window is clamped to it, so zooming out stops at the data.
    const bufferRange = ref<{ from: number, to: number } | null>(null)
    // How many bars the chart asks for: 0 means "as many as fit the width".

    const histogramBucketOverride = ref<number>(readBucketOverride())
    const histogramWidth = ref<number>(0)
    const loading = ref<boolean>(false)
    // Message from the backend (a bad query, a failed read), shown instead of the
    // rows so a broken query never looks like an empty buffer.
    const viewError = ref<string>("")
    const dataSource = ref<DataSource | null>(null)
    const searchbar = ref<string>("")
    const correlationFilter = ref<string>("")
    const tracesRows = ref<Record<string, TraceRow>>({})
    const facetSort = ref<SortPropName>("label")

    const initSettings = ref<InitSettings>()

    const drawer = ref<{
        row?: Row,
        idx?: number
    }>({})

    // oldest on top, newest at the bottom: the order a log tail reads in
    const layout = ref<Layout>(new Layout('main', { leftColWidth: 300, drawerColWidth: 900, maxMessages: 1000, middlewares: [], entriesOrder: 'asc' }))

    let confirmFn: (() => void) | null = null;

    const setPassword = (pass: string, store: boolean = true) => {
        password.value = pass
        if (store) {
            storageApp.add({ password: pass }, "main")
        }
    }

    const getPassword = (): string => {
        if (!password.value) {
            password.value = storageApp.getOne("main")?.password || ""
        }
        return password.value
    }

    const confirm = (msg: string, fn: () => void) => {
        confirmMsg.value = msg
        confirmShow.value = true
        confirmFn = fn
    }

    const confirmProcess = async (confirm: boolean) => {
        if (confirm && confirmFn) {
            await confirmFn()
        }
        confirmFn = null
        confirmMsg.value = ""
        confirmShow.value = false
    }

    const timeframeActive = computed(() => datepicker.value.from > 0 || datepicker.value.to > 0)

    const datepickerLabel = computed(() => {
        if (!timeframeActive.value) {
            return 'All time'
        }

        const from = datepicker.value.from > 0 ? moment(datepicker.value.from * 1000) : undefined
        const to = datepicker.value.to > 0 ? moment(datepicker.value.to * 1000) : undefined

        if (from && to && from.format('YYYY-MM-DD') === to.format('YYYY-MM-DD')) {
            // a short range is seconds wide: minutes alone would read as isempty
            const seconds = to.diff(from, 'second')
            return seconds < 120
                ? `${from.format('HH:mm:ss')} – ${to.format('HH:mm:ss')}`
                : `${from.format('MMM DD, HH:mm')} – ${to.format('HH:mm')}`
        }

        const start = from ? from.format('MMM DD, HH:mm') : 'beginning'
        const until = to ? to.format('MMM DD, HH:mm') : 'now'

        return `${start} – ${until}`
    })

    /**
     * The expression the backend evaluates. A timeframe is a time WINDOW, not
     * a predicate: it travels as from/to bounds (which the engine applies
     * with a comparison before any query evaluation) instead of ts terms
     * inside the query. Keeping it out of the expression also keeps the
     * chart's incremental answers reusable across zooms.
     */
    const effectiveQuery = computed(() => breserQuery.value.trim())

    /**
     * Applies a timeframe and zooms the chart into it.
     *
     * The chart has to follow the selection, otherwise a one hour window is drawn
     * as a sliver of two months and there is nothing to read in it.
     */
    /**
     * Applies a range and zooms the chart adaptively around it.
     *
     * The chart does not stretch the selection over its whole width: the selection
     * keeps about half of it, with the neighbouring time on either side. That
     * context is what makes a selection movable — slide it and the window follows,
     * dragging an edge outward zooms out, picking a smaller slice zooms in.
     */
    const applyTimeframe = (range: { from: number, to: number }) => {
        loadCursor.value = null

        if (range.from <= 0 && range.to <= 0) {
            viewRange.value = null
            datepicker.value = { from: 0, to: 0 }
            void loadFacets(true)
            void loadPage()
            return
        }

        {
            const bounds = bufferRange.value
            const now = Date.now()
            // an open side is not a point: the end is now, the start is the
            // buffer's beginning. (An open end used to be read as from + 1s,
            // which zoomed the chart into a two-second sliver — it looked as if
            // the chart had not reloaded at all.)
            const fromMs = range.from > 0 ? range.from * 1000 : (bounds?.from ?? now)
            const toMs = range.to > 0 ? range.to * 1000 : now
            const span = Math.max(1000, toMs - fromMs)
            // half a span of context on each side puts the selection at 50%
            const padding = span / 2

            let viewFrom = fromMs - padding
            let viewTo = toMs + padding

            if (bounds) {
                if (viewTo - viewFrom >= bounds.to - bounds.from) {
                    // a window wider than the whole buffer is the whole buffer
                    viewFrom = bounds.from
                    viewTo = bounds.to
                } else {
                    // keep the same span, just slide it inside the data
                    if (viewFrom < bounds.from) {
                        viewTo += bounds.from - viewFrom
                        viewFrom = bounds.from
                    }
                    if (viewTo > bounds.to) {
                        viewFrom -= viewTo - bounds.to
                        viewTo = bounds.to
                    }
                }
            }

            viewRange.value = { from: Math.round(viewFrom), to: Math.round(viewTo) }
        }

        datepicker.value = { from: range.from, to: range.to }

        // the timeframe narrows the reads: the sidebar counts and the chart's
        // "in window" number describe that same window, so recount them too
        void loadFacets(true)
        void loadPage()
    }

    /** The chart's smallest zoom: a millisecond-wide view is useless. */
    const ZOOM_MIN_SPAN_MS = 1000

    let histogramTimer: ReturnType<typeof setTimeout> | undefined

    /** The wheel fires dozens of times a second: coalesce the chart reads. */
    const scheduleHistogram = () => {
        if (histogramTimer !== undefined) {
            return
        }

        histogramTimer = setTimeout(() => {
            histogramTimer = undefined
            void loadHistogram()
        }, 60)
    }

    const setView = (view: { from: number, to: number } | null) => {
        viewRange.value = view
        scheduleHistogram()
    }

    /**
     * Zooms the chart to a range (ms). A zoom is a change of the *view*: the
     * rows, the facets and the timeframe filter are not touched by it.
     */
    const zoomTo = (range: { from: number, to: number }) => {
        const bounds = bufferRange.value
        let from = Math.min(range.from, range.to)
        let to = Math.max(range.from, range.to)

        if (to - from < ZOOM_MIN_SPAN_MS) {
            // a sliver drag still zooms in to the smallest useful view
            const centre = (from + to) / 2
            from = centre - ZOOM_MIN_SPAN_MS / 2
            to = from + ZOOM_MIN_SPAN_MS
        }

        if (bounds) {
            if (from < bounds.from) {
                to += bounds.from - from
                from = bounds.from
            }
            if (to > bounds.to) {
                from -= to - bounds.to
                to = bounds.to
            }
            from = Math.max(from, bounds.from)
            to = Math.min(to, bounds.to)
        }

        if (to - from <= 0 || (bounds && to - from >= bounds.to - bounds.from)) {
            // the whole buffer is not a zoom
            if (viewRange.value !== null) {
                setView(null)
            }
            return
        }

        setView({ from: Math.round(from), to: Math.round(to) })
    }

    /**
     * Zooms around a moment (the wheel's pointer): the anchor keeps its place
     * while the view stretches. `factor` < 1 zooms in, > 1 zooms out; the
     * whole buffer is the outer limit.
     */
    const zoomAt = (anchorMs: number, factor: number) => {
        const bounds = bufferRange.value
        const view = viewRange.value ?? bounds

        if (!view) {
            return
        }

        const span = view.to - view.from
        if (span <= 0) {
            return
        }

        const boundsSpan = bounds ? bounds.to - bounds.from : span
        const wanted = Math.min(boundsSpan, Math.max(ZOOM_MIN_SPAN_MS, span * factor))

        if (wanted >= boundsSpan) {
            if (viewRange.value !== null) {
                setView(null)
            }
            return
        }

        const anchor = Math.min(view.to, Math.max(view.from, anchorMs))
        const share = (anchor - view.from) / span
        let from = anchor - share * wanted
        let to = from + wanted

        if (bounds) {
            if (from < bounds.from) {
                to += bounds.from - from
                from = bounds.from
            }
            if (to > bounds.to) {
                from -= to - bounds.to
                to = bounds.to
            }
        }

        setView({ from: Math.round(from), to: Math.round(to) })
    }

    /**
     * A view of `span` milliseconds centred on `centre`, slid inside the
     * buffer. The whole buffer is not a zoom, so that is null.
     */
    const slideView = (centre: number, span: number): { from: number, to: number } | null => {
        const bounds = bufferRange.value

        let from = centre - span / 2
        let to = from + span

        if (bounds) {
            if (from < bounds.from) {
                to += bounds.from - from
                from = bounds.from
            }
            if (to > bounds.to) {
                from -= to - bounds.to
                to = bounds.to
            }
            from = Math.max(from, bounds.from)
            to = Math.min(to, bounds.to)
        }

        if (to - from <= 0 || (bounds && to - from >= bounds.to - bounds.from)) {
            return null
        }

        return { from: Math.round(from), to: Math.round(to) }
    }

    /**
     * Brings a time range (the rows on screen, or a moment on the minimap)
     * into the chart's view: pans the view to it, keeping the zoom's span when
     * it fits. A range wider than the view widens the view just enough to hold
     * it.
     */
    const focusView = (range: { from: number, to: number }) => {
        const bounds = bufferRange.value
        const view = viewRange.value

        if (!bounds || !view) {
            return
        }

        const span = view.to - view.from
        const rowsSpan = Math.max(1, range.to - range.from)
        const wanted = Math.min(bounds.to - bounds.from, rowsSpan >= span ? rowsSpan * 1.1 : span)
        const next = slideView((range.from + range.to) / 2, wanted)

        if (!next) {
            setView(null)
            return
        }

        setView(next)
    }

    /** How many band-widths of the view are left ahead of the rows when following. */
    const FOLLOW_LEAD = 1

    /**
     * A single slide stays within a few band-widths of the rows (and at least
     * this share of the view, so a dense table still moves the chart): a scroll
     * slides the chart, a reload of the rows does not teleport it across the
     * buffer — the slide takes the steps, one scroll event at a time.
     */
    const FOLLOW_MAX_BANDS = 3
    const FOLLOW_MIN_SHARE = 0.02

    // The last position the follow saw: whether the rows were inside the view,
    // and which view that was. Only a crossing moves the chart.
    let followInside = false
    let followView = ""

    /**
     * Keeps the rows on screen inside the chart's view: as the table scrolls
     * them past an edge, the view slides along so the highlight never leaves
     * the chart. The zoom's span is kept; a spread of rows wider than the view
     * is centred, and one band-width of the view is left ahead of the rows so
     * the next scroll step does not re-read the chart at once.
     *
     * Only a crossing moves the chart. Rows that were already outside the view
     * — it was zoomed or panned elsewhere, or a reload of the buffer put them
     * there — leave the view where it is and show the edge marker instead; a
     * jump that large is not the chart "sliding along" with the table.
     */
    const followRows = (range: { from: number, to: number }) => {
        const view = viewRange.value

        if (!view) {
            followInside = false
            followView = ""
            return
        }

        const id = `${view.from}:${view.to}`
        const inside = range.from >= view.from && range.to <= view.to

        if (inside) {
            followInside = true
            followView = id
            return
        }

        if (!followInside || followView !== id) {
            followInside = false
            followView = id
            return
        }

        // only steer a chart that has settled on the view it was asked for:
        // while a read is in flight the drawn bars are the previous view's
        const asked = histogramView.value
        if (!asked || asked.from !== view.from || asked.to !== view.to) {
            return
        }

        const span = view.to - view.from
        const rowsSpan = Math.max(1, range.to - range.from)
        const centreNow = (view.from + view.to) / 2
        let centre = centreNow

        if (rowsSpan >= span) {
            centre = (range.from + range.to) / 2
        } else if (range.from < view.from) {
            centre = range.from - rowsSpan * FOLLOW_LEAD + span / 2
        } else if (range.to > view.to) {
            centre = range.to + rowsSpan * FOLLOW_LEAD - span / 2
        } else {
            return
        }

        // slide, do not jump: a few bands at a time, never across the buffer
        const maxShift = Math.max(span * FOLLOW_MIN_SHARE, rowsSpan * FOLLOW_MAX_BANDS)
        centre = centreNow + Math.min(maxShift, Math.max(-maxShift, centre - centreNow))

        const next = slideView(centre, span)
        if (!next || (next.from === view.from && next.to === view.to)) {
            return
        }

        setView(next)
        // the rows have just left the chart: the read is what brings them back
        void loadHistogram()

        followInside = true
        followView = `${next.from}:${next.to}`
    }

    /**
     * Puts the chart back on the whole buffer. It only clears the zoom: the
     * timeframe filter (the chip in the top bar) is a filter, not a view.
     */
    const resetZoom = () => {
        if (viewRange.value === null) {
            return
        }

        viewRange.value = null
        void loadHistogram()
    }

    const clearTimeframe = () => {
        viewRange.value = null
        datepicker.value = { from: 0, to: 0 }
        loadCursor.value = null
        void loadFacets(true)
    }

    const zoomedIn = computed(() => {
        const view = viewRange.value
        const bounds = bufferRange.value

        if (!view) {
            return false
        }
        if (!bounds) {
            return true
        }

        // a view that happens to be the whole buffer is not a zoom
        return view.from > bounds.from + 1000 || view.to < bounds.to - 1000
    })

    const openLogDrawer = (row: Row, delta: number = 0) => {
        closeLogDrawer()

        if (delta !== 0) {
            for (let i = 0; i <= displayRows.value.length; i++) {
                if (displayRows.value[i].id !== row.id) {
                    continue
                }
                row = displayRows.value[i + delta]
                break
            }
        }

        if (!row) {
            return
        }

        row.open = true;
        row.opened = true;
        openedIds.value.add(row.id)
        drawer.value.row = row;

    }

    const closeLogDrawer = () => {
        if (!drawer.value.row) {
            return
        }
        drawer.value.row.open = false
        drawer.value.row.opened = true;
        drawer.value.row = undefined
    }

    // ---------------------------------------------------------------------
    // Deep links: the URL carries the view someone wants a person to see —
    // the query, the time window and one record's drawer (what the API's
    // ui-link operation builds for an agent).
    // ---------------------------------------------------------------------

    /** Reads q / from / to from the page URL into the store, before the first
     *  load. The link's from/to are milliseconds (the read API's unit); the
     *  datepicker holds seconds. */
    const applyDeepLink = (): boolean => {
        const params = new URLSearchParams(window.location.search)

        const q = params.get("q")
        if (q) {
            breserQueryError.value = ""
            breserQuery.value = q
            searchbar.value = q
        }

        const from = Number(params.get("from") || 0)
        const to = Number(params.get("to") || 0)
        if (from > 0 || to > 0) {
            datepicker.value = { from: Math.round(from / 1000), to: Math.round(to / 1000) }
            viewRange.value = null
        }

        return Boolean(q || from > 0 || to > 0 || params.get("record"))
    }

    /** Opens the drawer of the record the URL names once the page holds it. */
    const openDeepLinkRecord = async (): Promise<boolean> => {
        const seq = Number(new URLSearchParams(window.location.search).get("record") || 0)
        if (!seq) {
            return false
        }

        for (let attempt = 0; attempt < 80; attempt++) {
            const row = displayRows.value.find(row => row.msg?.seq === seq)
            if (row) {
                openLogDrawer(row)
                return true
            }
            await new Promise(resolve => setTimeout(resolve, 50))
        }

        return false
    }

    // ---------------------------------------------------------------------
    // The copilot's view actions: ui_view asks the UI to change what the
    // table shows (and optionally open a record). The copilot's chat applies
    // them here; the snapshot before the change is what its Undo restores.
    // ---------------------------------------------------------------------

    /** What the copilot's system prompt sees: the view the message was asked about. */
    const copilotContext = () => ({
        q: breserQuery.value,
        from: datepicker.value.from > 0 ? datepicker.value.from * 1000 : 0,
        to: datepicker.value.to > 0 ? datepicker.value.to * 1000 : 0,
        order: layout.value.settings.entriesOrder,
        rows: displayRows.value.length,
    })

    const copilotSnapshot = (): CopilotViewSnapshot => ({
        q: searchbar.value || breserQuery.value || "",
        from: datepicker.value.from > 0 ? datepicker.value.from * 1000 : 0,
        to: datepicker.value.to > 0 ? datepicker.value.to * 1000 : 0,
        order: layout.value.settings.entriesOrder,
        facets: selectedFacetValues(),
    })

    const clearFacetSelection = () => {
        for (const name in facets.value) {
            facets.value[name].items.forEach(item => item.selected = false)
        }
    }

    /**
     * Applies a ui_view action to the table (query, window, order, facet
     * selection, a record's drawer) and returns the view it replaced, for
     * Undo. null when nothing changed.
     */
    const copilotApplyView = (view: CopilotViewArgs): CopilotViewSnapshot | null => {
        const before = copilotSnapshot()
        let changed = false

        if (view.reset) {
            searchbar.value = ""
            clearFacetSelection()
            layout.value.settings.entriesOrder = "asc"
            applyTimeframe({ from: 0, to: 0 })
            changed = true
        }
        if (typeof view.q === "string") {
            breserQueryError.value = ""
            breserQuery.value = view.q
            searchbar.value = view.q
            changed = true
        }
        if (Array.isArray(view.facets)) {
            clearFacetSelection()
            for (const entry of view.facets) {
                const cut = entry.indexOf(":")
                if (cut <= 0) continue
                const name = entry.slice(0, cut)
                const value = entry.slice(cut + 1)
                const facet = facets.value[name]
                if (!facet) continue
                for (const item of facet.items) {
                    if (item.label === value) item.selected = true
                }
            }
            changed = true
        }
        if (view.order === "asc" || view.order === "desc") {
            layout.value.settings.entriesOrder = view.order
            changed = true
        }
        if (typeof view.from === "number" || typeof view.to === "number") {
            applyTimeframe({
                from: Math.max(0, Math.round((view.from ?? 0) / 1000)),
                to: Math.max(0, Math.round((view.to ?? 0) / 1000)),
            })
            changed = true
        }
        if (typeof view.record === "number" && view.record > 0) {
            void openRecordBySeq(view.record)
            changed = true
        }

        return changed ? before : null
    }

    const copilotRestoreView = (snapshot: CopilotViewSnapshot) => {
        breserQueryError.value = ""
        breserQuery.value = snapshot.q
        searchbar.value = snapshot.q
        clearFacetSelection()
        for (const [name, values] of Object.entries(snapshot.facets || {})) {
            const facet = facets.value[name]
            if (!facet) continue
            for (const item of facet.items) {
                if (values.includes(item.label)) item.selected = true
            }
        }
        if (snapshot.order === "asc" || snapshot.order === "desc") {
            layout.value.settings.entriesOrder = snapshot.order
        }
        applyTimeframe({
            from: Math.max(0, Math.round((snapshot.from ?? 0) / 1000)),
            to: Math.max(0, Math.round((snapshot.to ?? 0) / 1000)),
        })
    }

    /** Opens the drawer of a record once the loaded window holds it. */
    const openRecordBySeq = async (seq: number): Promise<boolean> => {
        for (let attempt = 0; attempt < 80; attempt++) {
            const row = displayRows.value.find(row => row.msg?.seq === seq)
            if (row) {
                openLogDrawer(row)
                return true
            }
            await new Promise(resolve => setTimeout(resolve, 50))
        }
        return false
    }

    const toggleRowMark = (row: Row) => {
        row.starred = !row.starred
        if (row.starred) {
            starredIds.value.add(row.id)
        } else {
            starredIds.value.delete(row.id)
        }
    }

    // Several tabs are supported: each tab is its own view over the shared
    // process buffer (its own query, filters, follow state and marks), and the
    // old cross-tab guard is gone — since records stopped travelling over the
    // websocket, tabs no longer fight over one client-side buffer. The only
    // thing tabs share is preferences in localStorage (page size, bucket
    // override, chart grouping and height).

    const filterCorrelated = (row: Message) => {
        if (!row.correlation_id) {
            return
        }
        filterCorrelatedId(row.correlation_id)
    }

    // The context of one record: the unfiltered records around its seq. Lifting
    // the filters while the line stays centred is what a search can't do alone
    // (issue #88). The user's query, window and facets are kept and come back
    // when the context is cleared.
    const CONTEXT_BEFORE = 10
    const CONTEXT_AFTER = 10
    const contextSeq = ref<number | null>(null)

    const showContext = (seq: number) => {
        if (!seq) {
            return
        }
        contextSeq.value = seq
        void loadPage()
    }

    const clearContext = () => {
        if (contextSeq.value === null) {
            return
        }
        contextSeq.value = null
        void loadPage()
    }

    // Jump to next/previous marked line (issue #88): the marks live in the
    // loaded window, so the jump walks it and the table scrolls to the row.
    const markedCursor = ref(-1)
    const jumpToMarked = (direction: 1 | -1): Row | null => {
        const rows = displayRows.value
        const marked: number[] = []
        rows.forEach((row, i) => { if (row.starred) marked.push(i) })
        if (marked.length === 0) {
            return null
        }
        let from = markedCursor.value
        if (drawer.value.row) {
            const open = rows.findIndex(r => r.id === drawer.value.row!.id)
            if (open >= 0) {
                from = open
            }
        }
        let target: number
        if (direction === 1) {
            target = marked.find(i => i > from) ?? marked[0]
        } else {
            target = [...marked].reverse().find(i => i < from) ?? marked[marked.length - 1]
        }
        markedCursor.value = target
        return rows[target]
    }

    const filterCorrelatedId = (id: string) => {
        correlationFilter.value = id
        refeshFilterCorrelated()
    }

    const refeshFilterCorrelated = () => {
        if (!correlationFilter.value || displayRows.value.length === 0) {
            return
        }

        let idx = 0
        if (layout.value.settings.entriesOrder === 'desc') {
            idx = displayRows.value.length - 1
        }

        let traces: Record<string, TraceRow> = {}
        let absStart = displayRows.value[idx].msg.timing && displayRows.value[idx].msg.timing!.start || 0
        let resolution = 1//(end - absStart) / 1000
        displayRows.value.forEach((r) => {
            if (!r.msg.timing) {
                return
            }

            let duration = r.msg.timing.duration

            if (r.msg.timing.end) {
                duration = r.msg.timing.end - r.msg.timing.start
            }

            traces[r.id] = {
                id: r.id,
                offset: (r.msg.timing!.start - absStart) / resolution,
                width: (duration || 1) / resolution,
                label: r.msg.timing?.label,
                style: r.msg.timing?.style || {}
            }
        })

        tracesRows.value = traces
    }

    const resetAllFiltersAndFacets = () => {
        clearAllFacets()
    }

    const resetCorrelationFilter = () => {
        correlationFilter.value = ""
    }

    /**
     * Pausing stops the view from following: the rows stay, new records are not
     * re-read. Resuming reads the newest window again.
     */
    const changeReceiveStatus = async (status: "following" | "paused") => {
        receiveStatus.value = status
        following.value = status === "following"

        if (demoMode.value) {
            demoStatus.value = status === "following" ? 'started' : 'stopped'
        }

        if (status === 'following') {
            await loadPage('replace')
            // a load also brings a new layout: ask for the facet counts again
            // so the columns marked faceted show up in the sidebar
            void loadFacets(true)
        }
    }


    const clearRowIds = () => {
        rowsIds.value = {}
    }

    const clearAllFacets = () => {
        for (let i in facets.value) {
            let f = facets.value[i]
            for (let i2 in f.items) {
                facets.value[f.name].items[i2].selected = false
            }
        }
    }

    const searchClear = () => {
        searchbar.value = ""
        breserEvalError.value = ""
    }

    const searchbarValid = computed(() => breserQueryError.value)

    const displayRows = computed(() => {
        // a rejected query or a failed read shows the message, not a stale table
        if (viewError.value.length > 0 || breserQueryError.value.length > 0) {
            return []
        }

        const selectedFacets: Record<string, string[]> = {}
        for (let i in facets.value) {
            facets.value[i].items.forEach(el => {
                if (el.selected) {
                    if (!selectedFacets[i]) {
                        selectedFacets[i] = []
                    }
                    selectedFacets[i].push(el.label)
                }
            })
        }

        // Everything else (query, facet selection including the origins,
        // ordering, paging) already happened in the process: only the
        // correlation drill-down narrows the window further.
        const response = rows.value.filter((r) => {
            if (correlationFilter.value && correlationFilter.value != r.msg.correlation_id) {
                return false;
            }
            return true
        })

        // the backend returns newest first; the layout decides how to present it
        return layout.value.settings.entriesOrder === 'desc' ? response : [...response].reverse()
    })

    const getUpdate = () => {
        return initSettings.value?.updateVersion
    }

    const isFacetActive = (name: string) => {
        for (let f in facets.value) {
            if (facets.value[f].name !== name) {
                continue
            }
            return facets.value[f].items.find(f => f.selected == true) != undefined
        }
        return false
    }

    const clearFacet = (name: string) => {
        for (let f in facets.value) {
            if (facets.value[f].name !== name) {
                continue
            }
            facets.value[f].items.forEach(f => {
                f.selected = false
            })
        }
    }

    const applySearchQuery = (query: string) => {
        breserQueryError.value = ""
        breserEvalError.value = ""
        breserQuery.value = query
    }

    // flush: "sync" — the query must be applied before the component's watcher
    // on store.searchbar starts the read (Vue 3.5 runs a component's pre-flush
    // watchers before the store's, so a batched update would read the old query)
    watch(searchbar, query => applySearchQuery(query), { flush: "sync" })

    // ---------------------------------------------------------------------
    // The window: every row on screen came from the process, already filtered,
    // ordered and facet counted. The UI keeps no buffer of its own.
    // ---------------------------------------------------------------------

    const setDataSource = (source: DataSource | null) => {
        dataSource.value = source
    }

    /** Facet values the user selected, as the backend expects them. */
    const selectedFacetValues = (): Record<string, string[]> => {
        const selected: Record<string, string[]> = {}

        for (const name in facets.value) {
            // sorted: the selection is a set, and the signature below must not
            // flip when the sidebar renders the items in another order
            const values = facets.value[name].items.filter(item => item.selected).map(item => item.label).sort()
            if (values.length > 0) {
                selected[name] = values
            }
        }

        return selected
    }

    /** Identifies the current facet selection, so a change can trigger a read. */
    const facetSelectionSignature = computed(() => JSON.stringify(selectedFacetValues()))

    /** Rebuilds the table rows from the current page. */
    const rebuildRows = () => {
        const items = page.value?.items ?? []
        const nextRows: Row[] = []
        const nextIds: Record<string, boolean> = {}

        for (const msg of items) {
            const { cells, fields, facets: rowFacets, correlationId } = buildRowContent(
                layout.value.columns,
                msg,
                layout.value.settings.correlationIdField,
            )

            if (!msg.correlation_id && correlationId) {
                msg.correlation_id = correlationId
            }

            nextIds[msg.id] = true
            nextRows.push({
                id: msg.id,
                orderKey: msg.order_key || 0,
                msg,
                cells,
                fields,
                facets: rowFacets,
                starred: starredIds.value.has(msg.id),
                opened: openedIds.value.has(msg.id),
            })
        }

        rows.value = nextRows
        rowsIds.value = nextIds
    }

    /** Rebuilds the facet sidebar from the counts the backend returned. */
    const rebuildFacets = (counts: Record<string, { value: string, count: number }[]>) => {
        const previous = facets.value
        const next: FacetValues = {}

        for (const name in counts) {
            next[name] = {
                name,
                toggled: previous[name] ? previous[name].toggled : true,
                items: counts[name].map(entry => ({
                    label: entry.value,
                    // the origins facet's values are machine labels: show them
                    // formatted, keep the raw label for the selection
                    display: name === ORIGIN_GROUP ? formatGroupValue(name, entry.value) : undefined,
                    count: entry.count,
                    selected: previous[name]?.items.find(item => item.label === entry.value)?.selected ?? false,
                })),
            }
        }

        facets.value = next
    }

    const newestSeq = computed(() => {
        const items = page.value?.items ?? []
        if (items.length === 0) {
            return 0
        }

        return Math.max(...items.map(item => item.seq ?? 0))
    })

    /** The time span the rows on screen actually cover, in milliseconds. */
    const loadedWindow = computed<{ from: number, to: number } | null>(() => {
        const items = page.value?.items ?? []
        if (items.length === 0) {
            return null
        }

        let from = Number.POSITIVE_INFINITY
        let to = Number.NEGATIVE_INFINITY

        for (const item of items) {
            if (!item.ts) {
                continue
            }
            from = Math.min(from, item.ts)
            to = Math.max(to, item.ts)
        }

        return Number.isFinite(from) ? { from, to } : null
    })

    /** How many records the window is holding on screen. */
    const loadedCount = computed(() => page.value?.items.length ?? 0)

    const oldestSeq = computed(() => {
        const items = page.value?.items ?? []
        if (items.length === 0) {
            return 0
        }

        return Math.min(...items.map(item => item.seq ?? 0).filter(seq => seq > 0))
    })

    /**
     * Reads one window from the backend.
     *
     * "replace" shows the newest matching records; "older" appends the page
     * before the oldest one already on screen, which is what scrolling up does.
     */
    const loadPage = async (mode: "replace" | "older" | "newer" = "replace"): Promise<LoadShift | null> => {
        if (mode === "replace" && !facetsLoaded.value) {
            facetsLoaded.value = true
            void loadFacets(true)
        }

        // A cursor places the first page (a click on the chart); going forward
        // lifts it, or the window could never grow past the bar that was clicked
        // and scrolling up would hit "end of window" in the middle of the range.
        if (mode === "newer" && loadCursor.value !== null) {
            loadCursor.value = null
        }
        if (!dataSource.value) {
            return null
        }

        loading.value = true
        startScanPolling()
        startStatsPolling()
        viewError.value = ""
        breserQueryError.value = ""

        const query: RecordsQuery = {
            query: effectiveQuery.value,
            facets: selectedFacetValues(),
            limit: pageSize.value,
            scan: DEFAULT_SCAN,
            descending: true,
            timeFrom: datepicker.value.from > 0 ? datepicker.value.from * 1000 : undefined,
            timeTo: readTimeTo(),
        }

        if (contextSeq.value !== null) {
            // the context read ignores the query, the facets and the window:
            // the records around the record are the point
            query.query = ""
            query.facets = {}
            query.timeFrom = undefined
            query.timeTo = undefined
            query.aroundSeq = contextSeq.value
            query.before = CONTEXT_BEFORE
            query.after = CONTEXT_AFTER
        }

        // Matching outside the column data must see every record: a query is
        // a full scan, and its progress is shown while it walks. A facet
        // selection reads the index, so it is a full scan too — a scan budget
        // here hid the older records a selection matched (the facet count
        // said 59.9K while the read returned a handful).
        const hasFacetSelection = Object.keys(selectedFacetValues()).length > 0
        if (effectiveQuery.value || hasFacetSelection) {
            query.fullScan = true
        }
        if (contextSeq.value !== null) {
            query.fullScan = false
        }
        if (effectiveQuery.value) {
            startScanPolling()
        }

        if (contextSeq.value !== null && mode !== "replace") {
            // the context window is centred on its record: it does not page
            return null
        }

        if (mode === "older") {
            if (!page.value?.hasMoreBefore || oldestSeq.value <= 0) {
                loading.value = false
                return null
            }
            query.beforeSeq = oldestSeq.value
        }

        if (mode === "newer") {
            if ((!page.value?.hasMoreAfter && !newerAvailable.value) || newestSeq.value <= 0) {
                loading.value = false
                return null
            }
            query.afterSeq = newestSeq.value
            newerAvailable.value = false
        }

        let shift: LoadShift | null = null

        try {
            const result = await dataSource.value.fetchPage(query)

            // the read is authoritative about whether anything newer exists
            newerAvailable.value = false

            if (mode === "newer") {
                // the pages are newest first, so the newer one goes on top
                const seen = new Set((page.value?.items ?? []).map(item => item.seq ?? item.id))
                const newer = result.items.filter(item => !seen.has(item.seq ?? item.id))

                if (newer.length === 0) {
                    // nothing arrived inside the window: the page keeps its
                    // rows AND its counts, and only the edges learn where
                    // the window ends. An empty answer is not a new page.
                    page.value = {
                        ...page.value!,
                        hasMoreAfter: result.hasMoreAfter,
                        hasMoreBefore: result.firstSeq < oldestSeq.value,
                    }
                } else {
                
                let items = [...newer, ...(page.value?.items ?? [])]
                let droppedAt: "top" | "bottom" | null = null
                let dropped = 0

                if (items.length > MAX_ROWS) {
                    // the user is walking forward: the far past is what goes
                    dropped = items.length - MAX_ROWS
                    items = items.slice(0, MAX_ROWS)
                    droppedAt = "bottom"
                }

                page.value = {
                    ...result,
                    items,
                    // the merged window now starts where the old one did
                    hasMoreBefore: result.firstSeq < oldestSeq.value,
                }

                shift = { added: newer.length, addedAt: "top", dropped, droppedAt }
                }

                // back at the head means following the process again
                if (!result.hasMoreAfter) {
                    following.value = true
                }
            } else if (mode === "older") {
                // de-duplicate by id: a page fetched while records were being
                // evicted can overlap with what is already on screen
                const seen = new Set((page.value?.items ?? []).map(item => item.seq ?? item.id))
                const older = result.items.filter(item => !seen.has(item.seq ?? item.id))

                if (older.length === 0) {
                    // nothing older inside the window: keep the page whole
                    page.value = {
                        ...page.value!,
                        hasMoreBefore: result.hasMoreBefore,
                        hasMoreAfter: result.hasMoreAfter,
                    }
                } else {
                
                // the pages are newest first, so the older one goes last
                let items = [...(page.value?.items ?? []), ...older]
                let droppedAt: "top" | "bottom" | null = null
                let dropped = 0

                if (items.length > MAX_ROWS) {
                    // walking backward: the far future is what goes
                    dropped = items.length - MAX_ROWS
                    items = items.slice(dropped)
                    droppedAt = "top"
                }

                const merged: RecordsPage = {
                    ...result,
                    items,
                    hasMoreBefore: result.hasMoreBefore,
                    // "load newer" is about records after the ones on screen, not
                    // after the page that was just fetched behind them
                    hasMoreAfter: result.lastSeq > newestSeq.value,
                }

                shift = { added: older.length, addedAt: "bottom", dropped, droppedAt }

                if (merged.hasMoreAfter) {
                    newerAvailable.value = true
                }
                page.value = merged
                }
                // walking back stops following the process
                following.value = false
            } else {
                const before = rows.value.map(row => row.id)
                page.value = result
                following.value = true
                shift = { added: result.items.length, addedAt: "top", dropped: 0, droppedAt: null }
                // a refresh replaces the page with the newest one: the rows
                // the reader is looking at shift by however many arrived (and
                // however many fell off the other end)
                const after = result.items.map(item => item.id)
                replaceShift.value = displayShift(before, after, layout.value.settings.entriesOrder === "desc")
            }

            rebuildRows()

            void loadHistogram()
        } catch (error: any) {
            const message = String(error?.message ?? error)

            if (error instanceof QueryError && error.kind === "parse") {
                // the query does not parse: showing stale rows would be a lie
                breserQueryError.value = message
            } else if (error instanceof QueryError && error.kind === "eval") {
                // the query parses but failed while evaluating a record: keep the
                // rows the user already had and warn instead of blanking the table
                breserEvalError.value = message
            } else {
                viewError.value = message
            }
        } finally {
            loading.value = false
        }

        return shift
    }

    /**
     * Reads the chart data. It follows the same query and facet selection as the
     * table, but always over the whole buffer, so the chart describes the log and
     * not the page.
     */
    /** The bucket count the next histogram read asks for. */
    const histogramBuckets = computed(() => bucketsForWidth(histogramWidth.value, histogramBucketOverride.value))

    /**
     * The chart reports its width. A width change that moves the bucket count
     * re-reads the histogram, so a wide window shows more detail instead of the
     * same sixty bars stretched.
     */
    const setHistogramWidth = (width: number) => {
        const previous = histogramBuckets.value

        histogramWidth.value = width

        if (histogramBuckets.value !== previous) {
            void loadHistogram()
        }
    }

    /** An explicit bar count; 0 restores the width driven default. */
    const setHistogramBucketOverride = (buckets: number) => {
        histogramBucketOverride.value = Math.max(0, Math.round(buckets || 0))
        persistBucketOverride(histogramBucketOverride.value)
        void loadHistogram()
    }

    // The latest chart read wins: live ticks and width changes can overlap,
    // and a slow response landing late used to overwrite a newer one.
    let histogramSeq = 0

    // The minimap's read is its own: it describes the whole buffer, so it only
    // changes when the data or the query does, not when the view zooms.
    let overviewSeq = 0
    let overviewAt = 0
    let overviewTimer: ReturnType<typeof setTimeout> | undefined
    const OVERVIEW_MIN_INTERVAL_MS = 1500

    const loadOverview = async () => {
        const source = dataSource.value
        if (!source || viewRange.value === null) {
            // unzoomed, the chart's own read is the overview
            return
        }

        const now = Date.now()
        if (now - overviewAt < OVERVIEW_MIN_INTERVAL_MS) {
            if (overviewTimer === undefined) {
                overviewTimer = setTimeout(() => {
                    overviewTimer = undefined
                    void loadOverview()
                }, OVERVIEW_MIN_INTERVAL_MS - (now - overviewAt))
            }
            return
        }

        const seq = ++overviewSeq
        overviewAt = now
        try {
            const next = await source.fetchHistogram({
                query: breserQuery.value,
                facets: selectedFacetValues(),
                scan: 0,
                buckets: bucketsForWidth(histogramWidth.value, 0),
            })

            if (seq !== overviewSeq) {
                return
            }
            overviewHistogram.value = next

            if (next.lastTs > next.firstTs) {
                bufferRange.value = { from: next.firstTs, to: next.lastTs }
            }
        } catch {
            // the minimap is orientation only: keep the last shape on a failure
        }
    }

    const loadHistogram = async () => {
        if (!dataSource.value) {
            return
        }

        if (histogramTimer !== undefined) {
            clearTimeout(histogramTimer)
            histogramTimer = undefined
        }

        const seq = ++histogramSeq
        histogramLoading.value = true
        startScanPolling()

        try {
            const wholeBuffer = viewRange.value === null
            const asked = wholeBuffer ? null : { ...viewRange.value! }

            const next = await dataSource.value.fetchHistogram({
                query: breserQuery.value,
                facets: selectedFacetValues(),
                // the chart describes the whole buffer, always: a cap made it
                // disagree with the records read (which full-scans a query)
                scan: 0,
                buckets: histogramBuckets.value,
                fromTs: viewRange.value?.from,
                toTs: viewRange.value?.to,
                group: groupBy.value ?? undefined,
            })

            if (seq !== histogramSeq) {
                return
            }
            histogram.value = next
            histogramView.value = asked

            if (wholeBuffer) {
                // an unzoomed read describes the whole buffer: it is the
                // minimap's data too, and it supersedes an overview in flight
                overviewHistogram.value = next
                overviewAt = Date.now()
                overviewSeq++

                if (next.lastTs > next.firstTs) {
                    bufferRange.value = { from: next.firstTs, to: next.lastTs }
                }
            } else {
                void loadOverview()
            }
        } catch {
            // A bad query already shows its error in the search bar; a
            // transient failure must not blank the chart — the last data
            // stays on screen until a read lands.
        } finally {
            if (seq === histogramSeq) {
                histogramLoading.value = false
            }
        }
    }

    /** Moves the page to the newest `pageSize` records below `cursorMs`. */
    const loadWindow = async (cursorMs: number | null) => {
        const end = datepicker.value.to > 0 ? datepicker.value.to * 1000 : null
        const start = datepicker.value.from > 0 ? datepicker.value.from * 1000 : null

        let next = cursorMs
        if (next !== null && end !== null) {
            next = Math.min(next, end)
        }
        if (next !== null && start !== null) {
            next = Math.max(next, start + 1)
        }

        // past the end of the timeframe means "nothing to slide: show the newest"
        if (next !== null && end !== null && next >= end - 1) {
            next = null
        }

        loadCursor.value = next

        if (next !== null) {
            // a window inside the timeframe is not following the process
            following.value = false
        }

        await loadPage("replace")
    }

    /** Forgets the window position: the next read starts at the newest records. */
    const resetWindow = () => {
        loadCursor.value = null
    }

    const setPageSize = (size: number) => {
        if (!PAGE_SIZES.includes(size as (typeof PAGE_SIZES)[number])) {
            return
        }

        pageSize.value = size

        try {
            window.localStorage.setItem(PAGE_SIZE_KEY, String(size))
        } catch {
            // a private window without storage still works, it just forgets
        }

        void loadPage("replace")
    }

    function groupByStored(): string | null {
        try {
            return localStorage.getItem(GROUP_BY_KEY)
        } catch {
            return null
        }
    }

    function chartHeightStored(): number {
        let raw: string | null = null

        // only the storage call is guarded: a programming error must not look like
        // "the user has no preference yet"
        try {
            raw = localStorage.getItem(CHART_HEIGHT_KEY)
        } catch {
            return 80
        }

        const stored = Number(raw)

        return Number.isFinite(stored) && stored > 0 ? clampChartHeight(stored) : 80
    }

    /** Sets the chart's height, clamped to what still draws a usable chart. */
    const setChartHeight = (height: number) => {
        const next = clampChartHeight(height)
        if (next === chartHeight.value) {
            return
        }

        chartHeight.value = next

        try {
            localStorage.setItem(CHART_HEIGHT_KEY, String(next))
        } catch {
            // a blocked storage must not break the drag
        }
    }

    /** Splits the chart's bars by a facet (null: one series). */
    const setGroupBy = (name: string | null) => {
        const next = name && name.length > 0 ? name : null
        if (next === groupBy.value) {
            return
        }

        groupBy.value = next

        try {
            if (next === null) {
                localStorage.removeItem(GROUP_BY_KEY)
            } else {
                localStorage.setItem(GROUP_BY_KEY, next)
            }
        } catch {
            // a blocked storage must not break the chart
        }

        void loadHistogram()
    }

    // A remembered facet may not exist in this buffer: fall back to one series.
    // An empty list means "not read yet", not "the facet is gone": the first read
    // can land before the layout is ready, and that used to drop the grouping.
    // Origins is not a facet and never drops.
    watch(facets, () => {
        if (groupBy.value === null || Object.keys(facets.value).length === 0) {
            return
        }
        if (groupBy.value !== ORIGIN_GROUP && !facets.value[groupBy.value]) {
            groupBy.value = null
            void loadHistogram()
        }
    })

    /** The upper time bound of the current read: the cursor if it is tighter. */
    const readTimeTo = (): number | undefined => {
        const fromTimeframe = datepicker.value.to > 0 ? datepicker.value.to * 1000 : 0
        const cursor = loadCursor.value ?? 0

        if (fromTimeframe > 0 && cursor > 0) {
            return Math.min(fromTimeframe, cursor)
        }
        if (fromTimeframe > 0) {
            return fromTimeframe
        }

        return cursor > 0 ? cursor : undefined
    }

    /**
     * Reads the facet counts for the current query.
     *
     * Separate from the page on purpose: scrolling through the window used to
     * replace the sidebar counts with the counts of the page that just arrived.
     */
    const FACETS_MIN_INTERVAL_MS = 1000
    // Heavy backend walks (a full search, the facet count, the chart) report
    // their progress per operation; the UI shows what is loading and how far
    // along it is instead of a silent wait.
    const opProgress = ref<Record<string, ScanStatus>>({})
    let scanPoll: ReturnType<typeof setInterval> | undefined

    const stopScanPolling = () => {
        if (scanPoll !== undefined) {
            clearInterval(scanPoll)
            scanPoll = undefined
        }
    }

    const startScanPolling = () => {
        if (scanPoll !== undefined) {
            return
        }
        scanPoll = setInterval(async () => {
            if (!dataSource.value) {
                return
            }
            try {
                opProgress.value = await dataSource.value.fetchScanStatus()
            } catch {
                // best effort: the reads themselves still complete
            }
            const anyRunning = Object.values(opProgress.value).some(p => p.running)
            if (!anyRunning && !loading.value && !facetsLoading.value && !histogramLoading.value) {
                stopScanPolling()
            }
        }, 300)
    }

    // Buffer statistics: what the process holds and what it may hold.
    const bufferStats = ref<BufferStats | null>(null)
    let statsPoll: ReturnType<typeof setInterval> | undefined

    const refreshBufferStats = async () => {
        if (!dataSource.value) {
            return
        }
        try {
            bufferStats.value = await dataSource.value.fetchBufferStats()
        } catch {
            // the stats line simply stays absent
        }
    }

    const startStatsPolling = () => {
        if (statsPoll !== undefined) {
            return
        }
        void refreshBufferStats()
        statsPoll = setInterval(() => {
            void refreshBufferStats()
            // heavy reads keep reporting even with every panel closed:
            // source loading says 'Loading sources…' in the sidebar
            if (dataSource.value) {
                void dataSource.value.fetchScanStatus()
                    .then(ops => {
                        const wasLoading = opProgress.value.sources?.running
                        opProgress.value = ops
                        // the load just finished: the row window and the chart
                        // may have stopped updating while it ran (the re-reads
                        // are throttled harder during a backfill), so refresh
                        // now that the buffer is settled
                        if (wasLoading && !ops.sources?.running) {
                            markNewData()
                        }
                    })
                    .catch(() => { /* best effort */ })
            }
        }, 3000)
    }

    const facetsLoading = ref(false)
    const histogramLoading = ref(false)
    let facetsLoadedAt = 0

    const loadFacets = async (force = false) => {
        if (!dataSource.value) {
            return
        }
        startStatsPolling()

        // A live stream refreshes the window twice a second; counting the facets
        // over the whole buffer that often would be the most expensive thing the
        // view does. Explicit question changes bypass the throttle.
        if (!force && (facetsLoading.value || Date.now() - facetsLoadedAt < FACETS_MIN_INTERVAL_MS)) {
            return
        }

        facetsLoading.value = true
        startScanPolling()

        try {
            const result = await dataSource.value.fetchFacets({
                query: effectiveQuery.value,
                facets: selectedFacetValues(),
                // always the whole buffer: a facet selection reads the index,
                // and an expression query's verdicts are memoised server-side
                // (a cap here made the counts disagree with the records read,
                // which has always full-scanned a query)
                scan: 0,
                timeFrom: datepicker.value.from > 0 ? datepicker.value.from * 1000 : undefined,
                timeTo: readTimeTo(),
            })

            rebuildFacets(result.facets)
            facetRecords.value = result.facetRecords
            facetsLoadedAt = Date.now()
        } catch {
            // a broken query already reports itself in the search bar
        } finally {
            facetsLoading.value = false
        }
    }

    const loadOlder = async (): Promise<LoadShift | null> => {
        return loadPage("older")
    }

    /** Loads the records that arrived after the ones on screen (walking forward). */
    const loadNewer = async (): Promise<LoadShift | null> => {
        return loadPage("newer")
    }

    // Records that arrived while the window is paged back. The window does not
    // follow them (that would undo the paging), but it can point them out.
    const newerAvailable = ref(false)

    /** True when the window is not at the newest records. */
    const hasNewer = computed(() => Boolean(page.value?.hasMoreAfter) || newerAvailable.value)
    const hasOlder = computed(() => Boolean(page.value?.hasMoreBefore))

    /**
     * What the read cost, in the terms the user cares about: how much was
     * examined and how long it took.
     */
    /** Where the loaded window sits in time — the scrollbar's job, done
     *  honestly: the bar only ever scrolled the loaded rows anyway. */
    const windowRange = computed(() => {
        const items = page.value?.items ?? []
        if (items.length === 0) {
            return ""
        }
        let min = items[0].ts
        let max = items[0].ts
        for (const it of items) {
            if (it.ts < min) min = it.ts
            if (it.ts > max) max = it.ts
        }
        const clock = (ms: number) => new Date(ms).toLocaleString(undefined, {
            month: "short", day: "numeric", hour: "2-digit", minute: "2-digit",
        })
        return `${clock(min)} – ${clock(max)}`
    })

    // What the last read cost — the counts live in the chart label and the
    // buffer stats; the sidebar keeps the timing.
    const scanLabel = computed(() => {
        const elapsed = page.value?.elapsedMs ?? 0
        return `read in ${formatDuration(elapsed)}`
    })

    /**
     * How a replace load moved the rows the reader was looking at, in rows (+
     * down, - up): a live refresh of the newest page replaces it, and the
     * table keeps the viewport on the same rows while the user is scrolled
     * away from the newest edge. null when the new page is not a shift of the
     * old one (a new query, a jump). The table applies it and clears it.
     */
    const replaceShift = ref<number | null>(null)
    const clearReplaceShift = () => {
        replaceShift.value = null
    }

    /** True while the window shows the newest records and follows new ones. */
    const following = ref<boolean>(true)
    let refreshTimer: ReturnType<typeof setTimeout> | null = null

    /**
     * Called when the process signals new records. The rows are re-read from the
     * query instead of being pushed into a buffer, so a new record obeys the same
     * filter and facet rules as every other row.
     */
    const markNewData = () => {
        if (!following.value) {
            // paged back: do not disturb the window, but say that there is more
            newerAvailable.value = true
            return
        }

        if (refreshTimer) {
            return
        }

        refreshTimer = setTimeout(() => {
            refreshTimer = null

            // Paging away from the newest records stops the follow. A refresh that
            // was already scheduled must not push the user back to the head.
            if (!following.value) {
                return
            }

            // a page is being read right now (a scroll into the older rows, a
            // jump): replacing the window under it would reset the rows the
            // reader is walking to. Wait for the read to land and try again.
            if (loading.value) {
                markNewData()
                return
            }

            void loadPage("replace")
            void loadFacets()
        }, opProgress.value.sources?.running ? 2000 : 500)
    }

    return {
        confirm,
        confirmShow,
        confirmMsg,
        confirmProcess,

        demoMode,
        embedMode,
        demoStatus,
        demoContent,
        status,

        getUpdate,

        receiveStatus,
        changeReceiveStatus,

        initSettings,
        modalShow,
        sourcesOpenColumns,

        setPassword,
        getPassword,


        resetAllFiltersAndFacets,
        filterCorrelated,
        filterCorrelatedId,
        correlationFilter,
        resetCorrelationFilter,
        contextSeq,
        showContext,
        clearContext,
        jumpToMarked,
        tracesRows,
        refeshFilterCorrelated,


        drawer,
        openLogDrawer,
        closeLogDrawer,

        layout,

        rows,
        rowsIds,
        clearRowIds,
        displayRows,
        page,
        histogram,
        histogramBuckets,
        histogramBucketOverride,
        setHistogramWidth,
        setHistogramBucketOverride,
        loadHistogram,
        loading,
        viewError,
        setDataSource,
        loadPage,
        loadOlder,
        loadFacets,
        loadWindow,
        resetWindow,
        setPageSize,
        pageSize,
        PAGE_SIZES,
        loadedWindow,
        loadedCount,
        loadCursor,
        loadNewer,
        hasNewer,
        newerAvailable,
        hasOlder,
        scanLabel,
        windowRange,
        facetsLoading,
        opProgress,
        bufferStats,
        refreshBufferStats,
        histogramLoading,
        startScanPolling,
        droppedCount: computed(() => page.value?.dropped ?? 0),
        markNewData,
        following,
        replaceShift,
        clearReplaceShift,
        facetSelectionSignature,

        facets,
        facetRecords,
        groupBy,
        setGroupBy,
        chartHeight,
        setChartHeight,
        isFacetActive,
        clearFacet,
        searchbar,
        searchbarValid,
        breserEvalError,
        searchClear,
        applySearchQuery,

        toggleRowMark,
        facetSort,

        datepicker,
        datepickerLabel,
        timeframeActive,
        clearTimeframe,
        applyTimeframe,
        applyDeepLink,
        openDeepLinkRecord,
        copilotContext,
        copilotApplyView,
        copilotRestoreView,
        zoomTo,
        zoomAt,
        resetZoom,
        focusView,
        followRows,
        overviewHistogram,
        zoomedIn,
        viewRange,
        bufferRange,
        effectiveQuery
    };
});
