<script setup lang="ts">
import { StyleValue, computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { Column, Row } from "./types"
import { Layout } from "./config"
import { columnFromField, type ColumnType } from "./rows"
import { storageLayout } from "./storage"
import Drawer from "./components/Drawer.vue"
import CopilotHost from "./copilot/CopilotHost.vue"
import { copilotState, sendMessage as sendCopilotMessage, setOpen as setCopilotOpen, initCopilot } from "./copilot/state"
import FacetComponent from "./components/Facet.vue"
import Modal from "./components/Modal.vue"
import AuthPrompt from "./components/AuthPrompt.vue"
import DemoBar from "./components/DemoBar.vue"
import UpdateBar from "./components/UpdateBar.vue"
import Confirm from "./components/ConfirmModal.vue"
import FeedbackModal from "./components/FeedbackModal.vue"
import Import from "./components/Import.vue"
import DockerPicker from "./components/DockerPicker.vue"
import SourcesPicker from "./components/SourcesPicker.vue"
import DoubleLeft from "./components/icon/DoubleLeft.vue"
import DoubleRight from "./components/icon/DoubleRight.vue"
import Dots from "./components/icon/Dots.vue"
import Flag from "./components/icon/Flag.vue"
import ArrowRightUp from "./components/icon/ArrowRightUp.vue"
import HideColumnIcon from "./components/HideColumnIcon.vue"
import FilterIcon from "./components/icon/Filter.vue"
import ExportLogs from "./components/ExportLogs.vue"
import ContextMenu from "./components/ContextMenu.vue";
import { useMainStore, InitSettings, LoadShift } from './store';
import { startDragging, endDragging, startColumnDragging } from './dragging';
import { initKeyEventListeners } from "./key_events"
import loadAnalytics from './analytics';
import { client } from "./api"
import { HttpDataSource } from "./data"
import type { DemoDataSource } from "./demo-data-source"
import TopBar from "./components/TopBar.vue"
import TimelineChart from "./components/TimelineChart.vue"
import Close from './components/icon/Close.vue';
import { useContextMenuStore } from './stores/contextMenu';
import { globalEventBus } from './event_bus';
import { useNotificationBarStore } from './stores/notificationBar';
import { hashStringToRgb, pageTitle } from './utils';
import { anchoredScrollTop, visibleTimeRange } from './scroll';

// the search bar runs Breser, so its help link points at the query language
// chapter of the Logdy docs
const BRESER_DOCS_URL = "https://logdy.dev/docs/breser/quick-start"

const store = useMainStore()

// The copilot rail is open per browser; initCopilot reads the persisted
// sessions and asks the server for its model instances.
initCopilot()
const toggleCopilot = () => setCopilotOpen(!copilotState.open)

const table = ref<HTMLElement>()

const columns = ref<Column[]>([])

/** A column set to "max" takes the rest of the table: the table then stretches
 *  to its container (it normally carries only the columns' px widths) and the
 *  marker column keeps a fixed width so it does not swallow the slack. */
const hasMaxWidth = computed(() => columns.value.some(col => col.width === 'max'))
const traceResolution = ref<number>(20)
const searchbar = ref<string>("")

// the inline query assistant: the search field's ✦ menu hands the query (and
// its parse error) to the copilot, which can fix it with ui_view
const queryCopilotOpen = ref(false)
const queryCopilotError = computed(() =>
  store.searchbarValid.length > 0
    ? `Invalid search query: ${store.searchbarValid}`
    : store.breserEvalError
      ? `Query could not be evaluated on every row: ${store.breserEvalError}`
      : "")
const askCopilotAboutQuery = (mode: "explain" | "fix") => {
  queryCopilotOpen.value = false
  const query = searchbar.value.trim()
  if (!query) {
    return
  }
  setCopilotOpen(true)
  if (!copilotState.instance) {
    // the copilot shows its own "not configured" notice
    return
  }
  sendCopilotMessage(mode === "fix"
    ? `Fix this query so it parses, then set it in the view with ui_view: \`${query}\`\nThe parser says: ${queryCopilotError.value}`
    : `Explain this query and how I could refine it: \`${query}\``)
}

const changeTraceResolution = (delta: number) => {
  if (traceResolution.value + delta <= 0) {
    return
  }

  traceResolution.value += delta
}

const leftColHidden = ref<boolean>(false)
console.log("Logdy version", __APP_VERSION__)

const toggleLeftCol = () => {
  leftColHidden.value = !leftColHidden.value
}

/** The left column's one context menu (buffer details, actions, facet order). */
const colMenuOpen = ref<boolean>(false)

const closeColMenuOnEscape = (event: KeyboardEvent) => {
  if (event.key === "Escape") {
    colMenuOpen.value = false
  }
}

watch(colMenuOpen, (open) => {
  if (open) {
    document.addEventListener("keydown", closeColMenuOnEscape)
  } else {
    document.removeEventListener("keydown", closeColMenuOnEscape)
  }
})

// A phone gets its own reading: the table's fixed column widths cut the lines
// off, so a narrow window shows the raw lines wrapped, the chart gives its room
// to them, and the filters open over the page (issue #82).
const narrow = ref(typeof window !== "undefined" && window.innerWidth < 640)
const mobileFilters = ref(false)
const onResize = () => {
  narrow.value = window.innerWidth < 640
  if (!narrow.value) {
    mobileFilters.value = false
  }
}

onBeforeUnmount(() => {
  document.removeEventListener("keydown", closeColMenuOnEscape)
  window.removeEventListener("resize", onResize)
})

watch(leftColHidden, () => {
  colMenuOpen.value = false
})

const openExport = () => {
  colMenuOpen.value = false
  store.modalShow = "export-logs"
}

const resetFilters = () => {
  colMenuOpen.value = false
  store.resetAllFiltersAndFacets()
}

const loadConfig = (load?: Layout) => {

  let layouts = load ? [load] : storageLayout.load()

  if (store.initSettings?.configStr) {
    console.log("Loading Layout from backend config")
    layouts = [JSON.parse(store.initSettings?.configStr)]
  }

  if (layouts[0]) {
    store.layout.loadFromObj(layouts[0])
  } else {
    store.layout.add({
      id: "",
      name: "raw",
      handlerTsCode: `(line: Message): CellHandler => {
          return { text: line.content || "-"}
      }`
    })
  }
}

// The row's background: the record's own style, plus the tint of its
// correlation value when the layout asks for whole lines (issue #89).
const rowStyle = (row: Row) => {
  const style: Record<string, string> = { ...((row.msg.style as Record<string, string>) || {}) }
  const corr = row.msg.correlation_id
  if (store.layout.settings.paintCorrelationRow && corr) {
    style.backgroundColor = hashStringToRgb(corr, 40)
  }
  return style
}

/** The origins the user has selected in the origins facet. */
const selectedOrigins = () => {
  const originFacet = (store.facets as Record<string, any>)["origins"]
  if (!originFacet) {
    return []
  }
  return (originFacet.items || []).filter((i: any) => i.selected).map((i: any) => i.label as string)
}

/**
 * The columns the window shows: the layout's visible ones, minus the columns
 * scoped to origins (issue #92) that the current origin selection does not
 * include. A column without `origins` shows for every origin; with no origin
 * selected yet nothing is narrowed.
 */
const loadColumnsFromLayout = () => {
  const selected = selectedOrigins()
  columns.value = store.layout.columns.filter(col => {
    if (col.hidden) {
      return false
    }
    if (!col.origins || col.origins.length === 0 || selected.length === 0) {
      return true
    }
    return col.origins.some((o: string) => selected.some((v: string) => v === o || v.startsWith(o + "|")))
  })
}

// Every layout change goes to the process as well as to localStorage: the
// server's loader hot-reloads logdy.config.json (an mtime check) and the
// facet index rebuilds from it. Without the server copy a column marked
// faceted never becomes a facet — the ingest-side index never hears of it —
// and other browsers see a stale layout.
const persistLayout = () => {
  storageLayout.update('main', store.layout as Layout)
  void client.configSave(JSON.stringify((store.layout as Layout).toObj(), null, '\t'), store.getPassword()).catch(() => {
    // demo mode or a server that cannot write: the local copy still holds
  })
}

const addRawColumn = () => {
  columnEdited({
    name: "raw",
    id: "new",
    width: 500,
    handlerTsCode: `(line: Message): CellHandler => {
    return { text: line.content || "-"}
}`
  })
}

// a JSON field picked in the row drawer becomes a real column: layout.add
// compiles its handler, then the usual persist + re-render follow
const addFieldColumn = (path: string, kind?: string) => {
  columnEdited(columnFromField(path, (kind || "string") as ColumnType))
}

/** The wizard's output: one declaration per picked field/mapping entry. */
const addColumnsFromWizard = (specs: Array<{ name: string, from: string, type: string, faceted?: boolean }>) => {
  for (const spec of specs) {
    const col = columnFromField(spec.from, (spec.type || "string") as ColumnType, spec.name)
    if (spec.faceted) {
      col.faceted = true
    }
    columnEdited(col)
  }
}

/** A load starts with a clean layout: the wizard's pick replaces every column
 *  (and carries the per-line parser for plain-text sources). */
const replaceColumnsFromWizard = (payload: { specs: Array<{ name: string, from: string, type: string, faceted?: boolean }>, parser?: string, raw?: boolean }) => {
  for (const col of [...store.layout.columns]) {
    store.layout.removeColumn(col.id)
  }
  store.layout.parser = payload.parser && payload.parser.trim() ? { tsCode: payload.parser } : undefined
  // the raw line is its own column unless the wizard's column setting turned
  // it off: the parser step is an addition, never a replacement for seeing
  // what was actually in the file
  if (payload.raw !== false) {
    store.layout.add({
      name: "raw",
      id: "new",
      width: 500,
      handlerTsCode: `(line: Message): CellHandler => {
    return { text: line.content || "-"}
}`,
    } as Column)
  }
  for (const spec of payload.specs) {
    const col = columnFromField(spec.from, (spec.type || "string") as ColumnType, spec.name)
    if (spec.faceted) {
      col.faceted = true
    }
    store.layout.add(col)
  }
  persistLayout()
  void render()
}

const columnEdited = (col: Column) => {
  if (col.id === 'new') {
    store.layout.add(col)
  } else {
    store.layout.update(col)
  }
  persistLayout()
  void render()
}

const layoutLoaded = (lt: Layout) => {
  store.layout = lt
  persistLayout()
  void render()
}

const render = async () => {
  store.rows = []
  store.clearRowIds()
  store.facets = {}
  loadColumnsFromLayout()
  // the process owns the buffer: the table shows a window it produced
  await store.loadPage()
  // loadPage fetches facets only once per session (a live stream would
  // otherwise recount them twice a second), but render() clears them — so a
  // layout change must ask for them again or the panel stays empty.
  void store.loadFacets(true)
}

const connectToWs = () => {
  let wsProto = window.location.protocol === 'https:' ? 'wss' : 'ws'
  const endpoint = wsProto + '://' + window.location.host + window.location.pathname + 'ws'
  console.log("Connecting to WS", endpoint)
  // The signal handshake: the socket only says that records arrived (a few
  // bytes per window); the rows are read over HTTP by the same query.
  const socket = new WebSocket(endpoint + '?password=' + store.getPassword() + '&signal=1');
  store.status = 'not connected'
  var wasOpened = false

  socket.onopen = () => {
    wasOpened = true
    store.status = 'connected'
    void render()
  }

  socket.onclose = () => {
    if (socket.CLOSED && wasOpened) {
      store.status = 'not connected'
      connectToWs()
    }
  }

  socket.onerror = (_: Event) => {
    socket.close()
    setTimeout(() => {
      console.log("Reconnecting to WS")
      connectToWs()
    }, 1000)
  }

  socket.onmessage = (msg: MessageEvent) => {
    let m = JSON.parse(msg.data)

    switch (m.message_type) {
      case "client_joined":
        client.setAuthToken(m.client_id);
        break
      case "new_data":
      case "log_bulk":
        // The UI keeps no rows of its own: new records are re-read through the
        // same query, so they obey the active filter and facet selection.
        store.markNewData()
        break
      default:
        // The socket is a change signal for the table, not a source of rows:
        // frames the UI does not need (counters, cursor status) are ignored.
        break
    }

  }
}

let demoSource: DemoDataSource | null = null

const loadDemoMode = async () => {
  store.status = 'connected'

  // faker and the demo generator are only needed in demo mode: they load as
  // their own chunk, never on the real UI
  const [{ DemoDataSource }, { setDemoLoadSink }] = await Promise.all([
    import("./demo-data-source"),
    import("./demo-sources"),
  ])

  demoSource = new DemoDataSource(
    () => store.layout.columns,
    () => store.layout.settings.correlationIdField,
    () => store.layout.settings.middlewares,
  )
  // two months of sample traffic, with a few incidents to look at
  demoSource.seed(store.demoContent === 'json')
  store.setDataSource(demoSource)

  // the Sources panel has no process to talk to in demo mode: its mock attaches
  // here, so a load brings generated lines and Reset buffer empties them again
  setDemoLoadSink({
    add: (count) => {
      if (!demoSource) {
        return
      }
      demoSource.add(count, store.demoContent === 'json')
      store.markNewData()
    },
    reset: () => {
      if (!demoSource) {
        return
      }
      demoSource.reset()
      store.markNewData()
    },
  })

  const numPerSec = 2
  await renderDemoMode()

  setInterval(() => {
    if (store.demoStatus === 'stopped' || !demoSource) {
      return
    }
    demoSource.add(1, store.demoContent === 'json')
    store.markNewData()
  }, (1 / numPerSec) * 1000)
}

/** The demo bar buttons add records to the local source, then re-read. */
const addDemoData = (count: number = 1) => {
  if (!demoSource) {
    return
  }
  demoSource.add(count, store.demoContent === 'json')
  // the same signal the process gives when records arrive, so a paged window is
  // pointed at the new records instead of being reset to the newest page
  store.markNewData()
}

const renderDemoMode = async () => {
  const demo = await import("./demo")
  store.layout = demo.getLayout(store.demoContent === 'json')
  store.layout.processMiddlewareHandlers()
  void render()
}


const updateSearchbar = () => {
  store.searchbar = searchbar.value
}

// jump between marked lines (n / p): the table scrolls to the marked row and
// the drawer opens on it; the marks live in the loaded window
globalEventBus.on('jump-marked', (direction: number) => {
  const row = store.jumpToMarked(direction === -1 ? -1 : 1)
  if (!row) {
    return
  }
  const idx = store.displayRows.indexOf(row)
  if (idx >= 0 && table.value) {
    table.value.scrollTop = Math.max(0, (idx - 3) * ROW_HEIGHT)
  }
  store.openLogDrawer(row)
})

globalEventBus.on('layout-changed', () => persistLayout())

globalEventBus.on('searchbar-update', (value: string) => {
  store.searchbar = value
  searchbar.value = value
})

const clearSearchbar = () => {
  store.searchClear()
  searchbar.value = ""
}

/**
 * A drag across the timeline zooms the chart's view only: it is not a filter,
 * so the rows, the counts and the scroll range stay as they are. The timeframe
 * chip in the top bar is the filter.
 */
const zoomTimeline = (range: { from: number, to: number }) => {
  store.zoomTo(range)
}

/** The wheel zooms the chart around the moment under the pointer. */
const zoomTimelineAt = (step: { anchorMs: number, factor: number }) => {
  store.zoomAt(step.anchorMs, step.factor)
}

/** The rows on screen sit outside the chart's view: bring the view to them. */
const revealRows = () => {
  if (visibleRange.value) {
    store.focusView(visibleRange.value)
  }
}

/** A click or drag on the minimap: centre the view on that moment. */
const panTimeline = (ts: number) => {
  store.focusView({ from: ts, to: ts })
}

/**
 * The table moved: keep the chart's view on the rows it is showing, so the
 * highlight never slides off the chart as they scroll. A live refresh that
 * shifts the rows under a still viewport does not come through here — the
 * chart is the user's, not the stream's.
 */
const keepChartOnRows = () => {
  if (visibleRange.value) {
    store.followRows(visibleRange.value)
  }
}

watch(() => store.initSettings?.received, (newVal?: boolean) => {
  if (newVal && store.initSettings?.analyticsEnabled) {
    loadAnalytics(false)
  }
})

const hideColumn = (col: Column) => {
  useMainStore().confirm("Are you sure you want to hide the column? You can always restore it in the settings", () => {
    col.hidden = true
    columnEdited(col)
  })
}

onMounted(async () => {
  window.addEventListener("resize", onResize)

  // a link from an agent (or a colleague) opens the view on its state: the
  // query and the window go in before the first load, the record's drawer
  // opens once the page holds it
  const deepLinked = store.applyDeepLink()
  if (deepLinked && store.searchbar) {
    // the input has its own ref: the store's value comes from typing, so the
    // link's query has to reach it here
    searchbar.value = store.searchbar
  }

  if (store.demoMode) {
    await loadDemoMode()
    loadAnalytics(true)
    await render()
    if (deepLinked) {
      void store.openDeepLinkRecord()
    }
  } else {
    // from here on the table is a view over the process buffer. The read API
    // takes the UI password — the same one the docker and sources panels use —
    // so a remote UI (bound to 0.0.0.0 with --ui-pass) sees its rows.
    const authedFetch: typeof fetch = (input, init) => {
      const url = new URL(String(input), window.location.href)
      const password = store.getPassword()
      if (password) {
        url.searchParams.set("password", password)
      }
      return window.fetch(url.toString(), init)
    }
    store.setDataSource(new HttpDataSource(authedFetch))
    await initWs()
    if (deepLinked) {
      void store.openDeepLinkRecord()
    }
  }


  initKeyEventListeners()

  // A wheel against the edge of the loaded window does not move the scroll, so it
  // fires no scroll event: without this the window would stop at its first page
  // and reaching further up (or down) would feel broken.
  //
  // Keeping the wheel moving against the edge flies through history (lnav
  // style): pages keep turning while the wheel is still going, and a single
  // flick still loads exactly one page. Each wheel event bumps wheelTick; a
  // flight continues only when a newer tick arrived while the page loaded.
  let wheelTick = 0
  const flyPage = async (direction: "older" | "newer") => {
    const startedTick = wheelTick
    const shift = direction === "older" ? await store.loadOlder() : await store.loadNewer()
    applyShift(shift)

    if (shift && wheelTick > startedTick) {
      await flyPage(direction)
    }
  }

  table.value?.addEventListener("wheel", (event: WheelEvent) => {
    wheelTick++

    const el = table.value
    if (!el || store.loading) {
      return
    }

    const atTop = el.scrollTop <= 2
    const atBottom = el.scrollTop + el.clientHeight >= el.scrollHeight - 2
    const desc = store.layout.settings.entriesOrder === "desc"

    if (atTop && event.deltaY < 0) {
      void flyPage(desc ? "newer" : "older")
    } else if (atBottom && event.deltaY > 0) {
      void flyPage(desc ? "older" : "newer")
    }
  }, { passive: true })

  table.value?.addEventListener("scroll", () => {
    recalcWindow()
    keepChartOnRows()

    // Scrolling towards an edge gets the rows beyond it, so the window follows
    // the scroll instead of ending at a page boundary.
    const el = table.value
    if (!el || store.loading) {
      return
    }

    const total = store.displayRows.length
    const desc = store.layout.settings.entriesOrder === "desc"
    // The RENDER window is block-quantised (smooth scrolling), so its edges
    // lag the scroll; the visible range is the honest signal for "the user
    // is at the edge".
    const nearTop = rowWindow.value.visibleStart <= PREFETCH
    const nearBottom = rowWindow.value.visibleEnd >= total - PREFETCH

    if (nearTop) {
      void (desc ? store.loadNewer() : store.loadOlder()).then(applyShift)
    } else if (nearBottom) {
      void (desc ? store.loadOlder() : store.loadNewer()).then(applyShift)
    }
  })

  // the window is recomputed whenever the rows change under it
  // immediate: in demo mode the rows are already there when this registers
  watch(() => store.displayRows.length, () => nextTick(recalcWindow), { immediate: true })

  // a new query or a facet selection is a new window, not a local filter
  watch(() => store.searchbar, () => {
    // the input has its own ref (it is what the user types into): the
    // copilot's view actions and the deep link set the store, so bring the
    // input along when they differ
    if (searchbar.value !== store.searchbar) {
      searchbar.value = store.searchbar
    }
    store.resetWindow()
    void store.loadPage()
    void store.loadFacets(true)
  })
  watch(() => store.facetSelectionSignature, () => {
    store.resetWindow()
    // the origin selection is what a per-origin column (issue #92) is shown by
    loadColumnsFromLayout()
    void store.loadPage()
    void store.loadFacets(true)
  })
  globalEventBus.on('reload-columns', () => loadColumnsFromLayout())
})

const postAuth = async () => {
  store.modalShow = ""
  // the status stops carrying the layout for an unauthenticated caller: now
  // that the password is known to be valid (or none is required), fetch it
  // again with the credential before loading the config
  const password = store.getPassword()
  if (password) {
    const authed = await client.sendGet<InitSettings>("status?password=" + encodeURIComponent(password))
    if (authed.status === 200 && authed.json) {
      store.initSettings = authed.json
      document.title = pageTitle(authed.json?.uiTitle)
    }
  }
  connectToWs()
  if (store.initSettings?.analyticsEnabled) {
    loadAnalytics(false)
  }
  loadConfig()
}

const initWs = async (): Promise<boolean> => {
  let init = await client.sendGet<InitSettings>("status")

  store.initSettings = init.json!
  document.title = pageTitle(init.json?.uiTitle)

  if (init.json) {
    useNotificationBarStore().processNotification(init.json?.updateVersion)
  }

  let passValid = await client.sendGet("check-pass?password=" + store.getPassword())
  if (store.initSettings.authRequired && passValid.status !== 200) {
    store.modalShow = "auth"
  } else {
    postAuth()
  }

  return true
}

// The table is a virtual list over the loaded rows: only the rows around the
// viewport are in the DOM, so a 20k row window scrolls like a 40 row one.
const ROW_HEIGHT = 20
const OVERSCAN = 12
const PREFETCH = 24
// Rows are rendered in blocks: the DOM only changes when the viewport crosses a
// block boundary. Re-rendering on every scroll event interrupts the browser's
// smooth scroll animation, which then keeps going on its own.
const BLOCK_ROWS = 50

const rowWindow = ref({ start: 0, end: 0, visibleStart: 0, visibleEnd: 0 })

const recalcWindow = () => {
  const el = table.value
  if (!el) {
    return
  }

  const header = el.querySelector("table.table tr") as HTMLElement | null
  const headOffset = header ? header.getBoundingClientRect().height : 0
  const total = store.displayRows.length

  // A shorter list must not leave the container scrolled past its own content, or
  // the window computes to "empty" and the table renders nothing but a spacer.
  const maxScroll = Math.max(0, total * ROW_HEIGHT + headOffset - el.clientHeight)
  if (el.scrollTop > maxScroll) {
    el.scrollTop = maxScroll
  }

  const visibleCount = Math.ceil(el.clientHeight / ROW_HEIGHT) + 1
  const firstVisible = Math.min(
    Math.max(0, Math.floor(Math.max(0, el.scrollTop - headOffset) / ROW_HEIGHT)),
    Math.max(0, total - 1),
  )

  const blockStart = Math.floor(firstVisible / BLOCK_ROWS) * BLOCK_ROWS

  rowWindow.value = {
    start: Math.max(0, blockStart - OVERSCAN),
    end: Math.min(total, blockStart + BLOCK_ROWS + visibleCount + OVERSCAN),
    visibleStart: Math.min(total, firstVisible),
    visibleEnd: Math.min(total, firstVisible + visibleCount),
  }
}

const visibleSlice = computed(() =>
  store.displayRows.slice(rowWindow.value.visibleStart, rowWindow.value.visibleEnd),
)

/** The time span the rows on screen cover, which is what the chart marks. */
const visibleRange = computed(() => {
  const rows = visibleSlice.value
  if (rows.length === 0) {
    return null
  }

  const range = visibleTimeRange(rows.map(row => row.msg.ts || 0))

  return range ? { ...range, count: rows.length } : null
})

/** Keeps the viewport where it is when rows appear above or are trimmed. */
const applyShift = (shift: LoadShift | null) => {
  const el = table.value
  if (!shift || !el) {
    return
  }

  // the shift is in the store's newest-first order; the table may show it
  // reversed (oldest on top), where "added at the top" is the other end
  el.scrollTop = anchoredScrollTop(el.scrollTop, shift, store.layout.settings.entriesOrder, ROW_HEIGHT)

  recalcWindow()
  keepChartOnRows()
}

// A live refresh replaces the newest page: keep the rows the reader is looking
// at where they are, unless they sit at the newest edge (there the new rows
// are what they are watching for).
watch(() => store.replaceShift, (shift) => {
  if (shift === null) {
    return
  }
  store.clearReplaceShift()
  const el = table.value
  if (!el) {
    return
  }
  const desc = store.layout.settings.entriesOrder === "desc"
  const atNewestEdge = desc ? el.scrollTop <= 2 : el.scrollTop + el.clientHeight >= el.scrollHeight - 2
  if (!atNewestEdge && shift !== 0) {
    el.scrollTop = Math.max(0, el.scrollTop + shift * ROW_HEIGHT)
  }
  recalcWindow()
  keepChartOnRows()
})

const OP_LABELS: Record<string, { label: string, title: string }> = {
  sources: { label: "Loading sources…", title: "Reading the picked files and services into the buffer" },
  records: { label: "Searching…", title: "Reading rows across the buffer" },
  facets: { label: "Counting facets…", title: "Counting facet values over the buffer" },
  histogram: { label: "Drawing chart…", title: "Binning the buffer into the chart" },
}

/** What the last source load put in the buffer, once it finishes. */
const sourcesLoaded = computed(() => {
  const p = store.opProgress.sources
  if (!p || p.running || p.scanned <= 0) {
    return ""
  }
  return `loaded ${p.scanned.toLocaleString()} lines`
})

/**
 * Every heavy backend operation that is running right now, with its progress
 * where the backend reports one: whatever is loading says so.
 */
const activeOps = computed(() => {
  const want: Array<[string, boolean]> = [
    ["sources", store.opProgress.sources?.running ?? false],
    ["records", store.loading],
    ["facets", store.facetsLoading],
    ["histogram", store.histogramLoading],
  ]

  return want
    .filter(([name, busy]) => busy || store.opProgress[name]?.running)
    .map(([name]) => {
      const meta = OP_LABELS[name] ?? { label: name, title: "" }
      const p = store.opProgress[name]
      return {
        name,
        label: meta.label,
        title: meta.title,
        scanned: p?.scanned ?? 0,
        total: p?.total ?? 0,
        matched: p?.matched ?? 0,
        elapsedMs: p?.elapsed_ms ?? 0,
        percent: p && p.total > 0 ? Math.min(100, Math.round((p.scanned / p.total) * 100)) : 0,
      }
    })
})

/** Operations shorter than this are not worth a status flash: the routine
 *  facet recount every second would otherwise blink the status line. */
const STATUS_SETTLE_MS = 400

/** The one operation the status line and the rail name while something heavy
 *  loads. Quick page reads only flip the loading flag and stay invisible. */
const leadingOp = computed(() => activeOps.value.find(op => {
  if (op.total <= 0 && op.scanned <= 0) {
    return false
  }
  // a source load reports no elapsed time; it is a user action worth naming at once
  return op.name === "sources" || op.elapsedMs >= STATUS_SETTLE_MS
}) ?? null)

/** One line per operation: what is running and how far. The status line keeps
 *  it to the progress; the hover title adds what it matched. */
const opText = (op: { label: string, scanned: number, total: number, matched: number, percent: number },
  withMatches = false) => {
  let text = op.label
  if (op.total > 0) {
    text += ` ${op.percent}% · ${op.scanned.toLocaleString()} of ${op.total.toLocaleString()} lines`
  } else if (op.scanned > 0) {
    text += ` ${op.scanned.toLocaleString()} lines`
  }
  if (withMatches && op.matched > 0) {
    text += ` · ${op.matched.toLocaleString()} matches`
  }
  return text
}

/** The left column's single status line: what is loading, else what the buffer
 *  holds. It replaces the stacked stats/loaded/read lines in one row. */
const counterLine = computed(() => {
  if (leadingOp.value) {
    return opText(leadingOp.value)
  }
  const stats = store.bufferStats
  if (stats) {
    let text = `${stats.records.toLocaleString()} records · ${formatBytes(stats.bytes)}`
    if (stats.bytes_limit > 0) {
      text += ` of ${formatBytes(stats.bytes_limit)}`
    }
    return text
  }
  return store.scanLabel
})

/** Hover text for the status line: every operation, the buffer and the read. */
const counterTitle = computed(() => {
  const parts: string[] = []
  for (const op of activeOps.value) {
    parts.push(opText(op, true) + (op.title ? ` — ${op.title}` : ""))
  }
  if (parts.length === 0) {
    parts.push(`${store.displayRows.length.toLocaleString()} rows on screen`)
  }
  const stats = store.bufferStats
  if (stats) {
    let buffer = `${stats.records.toLocaleString()} records · ${formatBytes(stats.bytes)}`
    if (stats.bytes_limit > 0) {
      buffer += ` of ${formatBytes(stats.bytes_limit)}`
    }
    if (stats.rss_bytes) {
      buffer += ` · process ${formatBytes(stats.rss_bytes)}`
    }
    parts.push(buffer)
  }
  if (sourcesLoaded.value) {
    parts.push(sourcesLoaded.value)
  }
  parts.push(store.scanLabel)
  return parts.join(" · ")
})

/** The rail under the status line: the leading op's progress. Its height is
 *  reserved, so any operation can run without the facets below moving. */
const railPercent = computed(() => leadingOp.value?.percent ?? 0)
const railIndeterminate = computed(() => leadingOp.value !== null && railPercent.value === 0)

const formatBytes = (bytes: number): string => {
  if (bytes >= 1 << 30) {
    return (bytes / (1 << 30)).toFixed(1) + " GB"
  }
  if (bytes >= 1 << 20) {
    return (bytes / (1 << 20)).toFixed(1) + " MB"
  }
  if (bytes >= 1 << 10) {
    return (bytes / (1 << 10)).toFixed(1) + " KB"
  }
  return bytes + " B"
}

/** The thumb was dragged: read the window at that time and show it from its top. */
const jumpToWindow = async (cursorMs: number | null) => {
  await store.loadWindow(cursorMs)
  await nextTick()

  if (table.value) {
    // the rows nearest the clicked moment: the newest of the loaded window are
    // at the top when newest is first, at the bottom when oldest is on top
    const desc = store.layout.settings.entriesOrder === "desc"
    table.value.scrollTop = desc ? 0 : table.value.scrollHeight
  }
  recalcWindow()
  keepChartOnRows()
}



const changeDemoMode = (mode: "json" | "string") => {
  store.demoContent = mode
  void renderDemoMode()
}

</script>

<template>
  <Modal @close="store.modalShow = ''" v-if="store.modalShow" :wide="store.modalShow == 'sources'">
    <AuthPrompt v-if="store.modalShow == 'auth'" @success="postAuth" />
    <Import v-if="store.modalShow == 'import'" :layout="(store.layout as Layout)" @layout-loaded="layoutLoaded" />
    <ExportLogs v-if="store.modalShow == 'export-logs'" :rows="store.rows" :visible-rows="store.displayRows"
      :layout="(store.layout as Layout)" />
    <DockerPicker v-if="store.modalShow == 'docker'" />
    <SourcesPicker v-if="store.modalShow == 'sources'" @replace-columns="replaceColumnsFromWizard" />
    <FeedbackModal v-if="store.modalShow == 'feedback'" />
  </Modal>
  <ContextMenu v-if="useContextMenuStore().display" />
  <Confirm />

  <UpdateBar v-if="useNotificationBarStore().display" />
  <DemoBar v-if="store.demoMode && !store.embedMode" @start="store.demoStatus = 'started'"
    @stop="store.demoStatus = 'stopped'" @mode="changeDemoMode" @add="addDemoData(100)" />
  <div class="shell"
    :class="{ 'demo': store.demoMode && !store.embedMode, embed: store.embedMode, 'update': useNotificationBarStore().display, 'mobile': narrow }">
    <div class="top-bar">
      <div class="left">
        <div class="logo">
          <a href="https://logdy.dev" target="_blank"><img src="/logdy-transparent.png" /></a>
        </div>
        <div class="docs link-style">
          <a href="https://logdy.dev/docs/quick-start" target="_blank">Docs
          </a>
          <ArrowRightUp style=""></ArrowRightUp>
        </div>
        <div class="docs link-style" @click="store.modalShow = 'feedback'" style="cursor:pointer">
          Leave feedback <Flag></Flag>
        </div>
      </div>
      <div class="right">
        <button v-if="narrow" class="btn mobile-filters" @click="mobileFilters = !mobileFilters" title="Filters">
          Filters
        </button>
        <input type="text" class="searchbar" id="searchbar-query" v-model="searchbar" @keyup.enter="updateSearchbar"
          placeholder="Type query, then hit 'Enter' (Breser syntax)" />
        <div class="search-copilot">
          <button class="search-copilot-btn" :class="{ active: queryCopilotOpen }" @click.stop="queryCopilotOpen = !queryCopilotOpen"
            title="Ask the copilot about this query" aria-label="Ask the copilot about this query">✦</button>
          <div v-if="queryCopilotOpen" class="search-copilot-menu" @click.stop>
            <button :disabled="!searchbar.trim()" @click="askCopilotAboutQuery('explain')">Explain this query</button>
            <button :disabled="!searchbar.trim() || !queryCopilotError" @click="askCopilotAboutQuery('fix')">Fix this query</button>
            <div class="search-copilot-foot">Runs in the copilot with your current view.</div>
          </div>
        </div>
        <!-- <button class="btn clear" @click="updateSearchbar" style="display: flex;align-items: center;">
          Search
          <CornerRightDown
            style="margin-left: 5px; border:1px solid white; border-radius: 2px; padding: 2px; height: 10px; width:10px" />
        </button> -->
        <a class="searchbar-docs" :href="BRESER_DOCS_URL" target="_blank" title="Breser query syntax documentation"
          aria-label="Breser query syntax documentation">?</a>
        <button class="btn clear" @click="clearSearchbar">
          <Close />
        </button>
        <!-- the error floats under the search field: it never squeezes the
             input or grows the bar -->
        <div class="search-errors" v-if="store.searchbarValid.length > 0 || store.breserEvalError.length > 0">
          <span class="search-error" v-if="store.searchbarValid.length > 0">Invalid search query: {{ store.searchbarValid
          }}.
            <br />
            <a :href="BRESER_DOCS_URL" target="_blank">Read the query syntax docs</a>
            <button class="search-error-copilot" @click="askCopilotAboutQuery('fix')">✦ Fix with copilot</button>
          </span>
          <span class="search-error" v-if="store.breserEvalError.length > 0">
            Query could not be evaluated on every row: {{ store.breserEvalError }}
          </span>
        </div>
      </div>
      <div class="end">
        <button class="btn copilot-toggle" :class="{ active: copilotState.open }" @click="toggleCopilot"
          title="The copilot reads the same API the table uses">
          <span class="copilot-glyph">✦</span> Copilot
        </button>
        <TopBar />
      </div>
    </div>
    <TimelineChart :histogram="store.histogram" :from="store.datepicker.from" :to="store.datepicker.to"
      :bucket-override="store.histogramBucketOverride" :zoomed="store.zoomedIn" :visible="visibleRange"
      :window-count="store.facetRecords" :group-by="store.groupBy" :facet-names="Object.keys(store.facets)"
      :chart-height="store.chartHeight" @height="store.setChartHeight"
      :overview="store.overviewHistogram" @pan="panTimeline"
      @zoom="zoomTimeline" @zoomstep="zoomTimelineAt" @resetzoom="store.resetZoom" @rows="revealRows"
      @bar="jumpToWindow"
      @width="store.setHistogramWidth" @buckets="store.setHistogramBucketOverride" @group="store.setGroupBy" />
    <div class="layout" :class="{ 'filters-open': mobileFilters }" @mouseup="endDragging">
      <div style="position: relative">
        <div class="left-col" :style="{ width: store.layout.settings.leftColWidth + 'px' }"
          :class="{ empty: leftColHidden }">
          <div class="left-corner">
            <button v-if="!leftColHidden" class="left-corner-btn" :class="{ open: colMenuOpen }"
              aria-haspopup="menu" :aria-expanded="colMenuOpen" aria-label="Column options"
              v-tooltip="'Buffer, actions and facet order'" @click="colMenuOpen = !colMenuOpen">
              <Dots width="16" height="16" />
            </button>
            <DoubleLeft v-if="!leftColHidden" class="left-corner-collapse" @click="toggleLeftCol" />
            <DoubleRight v-if="leftColHidden" class="left-corner-collapse" @click="toggleLeftCol" />
          </div>
          <template v-if="!leftColHidden">
            <div class="counter">
              <div class="counter-line">
                <span class="counter-text" :title="counterTitle">{{ counterLine }}</span>
              </div>
              <div class="counter-rail" :class="{ on: !!leadingOp, indeterminate: railIndeterminate }">
                <span :style="{ width: railPercent + '%' }"></span>
              </div>
            </div>
            <FacetComponent :facets="store.facets" :sort="store.facetSort" />
          </template>
        </div>
        <template v-if="colMenuOpen && !leftColHidden">
          <div class="left-menu-overlay" @click="colMenuOpen = false"></div>
          <div class="left-menu">
            <button class="left-menu-item" @click="openExport">
              <svg width="15" height="15" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5"
                stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d="M8 2v8M5 7l3 3 3-3M3 12v2h10v-2" />
              </svg>
              Export messages
            </button>
            <button class="left-menu-item" @click="resetFilters">
              <svg width="15" height="15" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5"
                stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d="M3 8a5 5 0 1 0 1.5-3.5M3 3v3h3" />
              </svg>
              Reset all filters
            </button>
            <div class="left-menu-sep"></div>
            <div class="left-menu-label">Sort facets</div>
            <div class="left-menu-seg">
              <button :class="{ on: store.facetSort === 'label' }" @click="store.facetSort = 'label'">Label</button>
              <button :class="{ on: store.facetSort === 'count' }" @click="store.facetSort = 'count'">Count</button>
            </div>
            <template v-if="store.correlationFilter">
              <div class="left-menu-sep"></div>
              <div class="left-menu-label">Correlation {{ store.correlationFilter }}</div>
              <div class="left-menu-seg">
                <button @click="changeTraceResolution(1)">-</button>
                <button @click="changeTraceResolution(-1)">+</button>
                <button @click="store.resetCorrelationFilter()">Reset</button>
              </div>
            </template>
            <template v-if="store.droppedCount > 0">
              <div class="left-menu-sep"></div>
              <div class="left-menu-warn"
                v-tooltip="'The buffer dropped its oldest records to stay within --buffer-size / --max-message-count'">
                {{ store.droppedCount.toLocaleString() }} oldest dropped · buffer full
              </div>
            </template>
            <div class="left-menu-sep"></div>
            <div class="left-menu-meta">
              <div v-if="store.bufferStats" class="left-menu-kv">
                <span>Buffer</span>
                <b>{{ store.bufferStats.records.toLocaleString() }} records · {{ formatBytes(store.bufferStats.bytes) }}<template
                    v-if="store.bufferStats.bytes_limit > 0"> of {{ formatBytes(store.bufferStats.bytes_limit) }}</template></b>
              </div>
              <div v-if="store.bufferStats?.rss_bytes" class="left-menu-kv">
                <span>Process</span><b>{{ formatBytes(store.bufferStats.rss_bytes) }}</b>
              </div>
              <div v-if="sourcesLoaded" class="left-menu-kv">
                <span>Loaded</span><b>{{ sourcesLoaded }}</b>
              </div>
              <div class="left-menu-kv">
                <span>Last read</span><b>{{ store.scanLabel }}</b>
              </div>
            </div>
          </div>
        </template>
      </div>

      <div>
        <div class="mid-col" :class="{ freeze: leftColHidden }" @mousedown="startDragging"></div>
      </div>
      <div class="right-col" ref="table">
        <div v-if="store.contextSeq !== null" class="context-banner">
          Showing the context around record #{{ store.contextSeq }} — the filters are lifted
          <button class="btn" @click="store.clearContext()">Back to the filter</button>
        </div>
        <div v-if="columns.length === 0" style="text-align: center; padding-top:100px; font-size: 20px;">

          <div v-if="useMainStore().status == 'not connected'" style="margin: 10px; padding: 5px;">Status: <strong>Not
              connected</strong></div>

          <template v-else>
            No columns yet — load your files in <strong>Log sources</strong> and pick the columns there<br />
            or <span class="clickable" @click="addRawColumn">add column with raw content now</span>.
          </template>
        </div>
        <template v-else>

          <table class="table" cellspacing="0" cellpadding="0" :data-rows="store.displayRows.length"
            :data-window="`${rowWindow.start}-${rowWindow.end}`"
            :style="hasMaxWidth ? { width: '100%' } : undefined">
            <tr>
              <th :style="hasMaxWidth ? { width: '24px' } : undefined"></th>
              <th v-for="col in columns" :style="{ width: col.width === 'max' ? 'auto' : col.width + 'px', cursor: 'auto' }" class="column-name"
                :data-col-id="col.id"
                @contextmenu.prevent="useContextMenuStore().show($event, { type: 'column_header', name: col.name })">
                <span style="cursor: auto;">{{ col.name }}</span>
                <FilterIcon v-if="col.faceted" :style="{ opacity: store.isFacetActive(col.name) ? 1 : 0.2 }" />
                <div class="hide-icon"
                  style="height: 12px; width: 12px; display: inline; visibility: hidden; opacity: 0.4; cursor: pointer; margin-left: 3px;"
                  @click="hideColumn(col)">
                  <HideColumnIcon />
                </div>
                <div class="header-border" @mousedown="startColumnDragging(col.id)">
                  &nbsp;</div>
              </th>
              <th v-if="store.correlationFilter">Trace
              </th>
            </tr>
            <tr v-if="rowWindow.start > 0" class="spacer" :style="{ height: rowWindow.start * ROW_HEIGHT + 'px' }">
              <td :colspan="columns.length + 2"></td>
            </tr>
            <tr class="row" :class="{ opened: row.opened, open: row.open }"
              v-for="row in store.displayRows.slice(rowWindow.start, rowWindow.end)"
              @click="store.openLogDrawer(row)"
              @contextmenu.prevent="useContextMenuStore().show($event, { type: 'row', seq: row.msg.seq || 0, correlationId: row.msg.correlation_id })"
              :style="rowStyle(row)">
              <td>
                <span class="mark" :class="{ active: row.starred }" @click.stop="store.toggleRowMark(row)">
                  ⬤
                </span>
              </td>
              <td class="cell" v-for="c, k2 in columns" :style="Object.assign(row.cells[k2].style as StyleValue || {},{
                  backgroundColor: (store.layout.settings.paintCorrelationIdCell && store.layout.settings.correlationIdField == c.name) ? hashStringToRgb(row.cells[k2].text||'', 40): ''
                } as StyleValue)"
                :class="{ 'cell-error': row.cells[k2].error }">
                <div v-if="row.cells[k2].allowHtmlInText" :style="{ width: columns[k2].width === 'max' ? '100%' : columns[k2].width + 'px' }"
                  v-html="row.cells[k2].text !== undefined ? row.cells[k2].text : row.cells[k2].error || '&nbsp;'"
                  @contextmenu.prevent="useContextMenuStore().show($event, { type: 'cell', value: row.cells[k2].text, columnId: c.id, error: row.cells[k2].error })">
                </div>
                <div v-else :style="{ width: columns[k2].width === 'max' ? '100%' : columns[k2].width + 'px' }"
                  @contextmenu.prevent="useContextMenuStore().show($event, { type: 'cell', value: row.cells[k2].text, columnId: c.id, error: row.cells[k2].error })">
                  {{ row.cells[k2].text !== undefined ? row.cells[k2].text : row.cells[k2].error || "&nbsp;" }}
                </div>

              </td>
              <td class="cell" v-if="store.correlationFilter" style="min-width: 50px;">
                <div v-if="store.tracesRows[row.id] && store.tracesRows[row.id].id === row.id" class="trace-block"
                  v-tooltip="store.tracesRows[row.id].label || ''" :style="{
                    width: store.tracesRows[row.id].width / traceResolution + 'px',
                    marginLeft: store.tracesRows[row.id].offset / traceResolution + 'px',
                    ...store.tracesRows[row.id].style
                  }">
                  {{ store.tracesRows[row.id].label || '&nbsp' }}
                </div>
                <template v-else>-</template>
              </td>
            </tr>
            <tr v-if="rowWindow.end < store.displayRows.length" class="spacer"
              :style="{ height: (store.displayRows.length - rowWindow.end) * ROW_HEIGHT + 'px' }">
              <td :colspan="columns.length + 2"></td>
            </tr>
          </table>

        </template>
        <!-- the narrow window's reading: the raw line, wrapped, one per record -->
        <div v-if="narrow" class="raw-list">
          <div class="raw-row" v-for="row in store.displayRows" :key="row.id" @click="store.openLogDrawer(row)">
            <span class="mark" :class="{ active: row.starred }" @click.stop="store.toggleRowMark(row)"></span>
            <pre class="raw-text">{{ row.msg.content || '' }}</pre>
          </div>
        </div>
      </div>
      <div class="drawer-col">
        <Drawer :row="store.drawer.row" :layout="(store.layout as Layout)" @close="store.closeLogDrawer"
            @add-column="addFieldColumn" @add-columns="addColumnsFromWizard" @replace-columns="replaceColumnsFromWizard" />
      </div>
      <CopilotHost />
    </div>
  </div>
</template>

<style scoped lang="scss"></style>
