<script setup lang="ts">
import { StyleValue, computed, nextTick, onMounted, ref, watch } from 'vue';
import { Column, Settings } from "./types"
import { Layout } from "./config"
import { columnFromField, type ColumnType } from "./rows"
import { storageLayout } from "./storage"
import Drawer from "./components/Drawer.vue"
import SettingsDrawer from "./components/SettingsDrawer.vue"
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
import Flag from "./components/icon/Flag.vue"
import ArrowRightUp from "./components/icon/ArrowRightUp.vue"
import HideColumnIcon from "./components/HideColumnIcon.vue"
import FilterIcon from "./components/icon/Filter.vue"
import ExportLogs from "./components/ExportLogs.vue"
import ContextMenu from "./components/ContextMenu.vue";
import { useMainStore, InitSettings, LoadShift } from './store';
import { startDragging, endDragging, startColumnDragging } from './dragging';
import * as demo from "./demo";
import { initKeyEventListeners } from "./key_events"
import loadAnalytics from './analytics';
import { client } from "./api"
import { HttpDataSource } from "./data"
import { DemoDataSource } from "./demo-data-source"
import TopBar from "./components/TopBar.vue"
import TimelineChart from "./components/TimelineChart.vue"
import Close from './components/icon/Close.vue';
import { useContextMenuStore } from './stores/contextMenu';
import { globalEventBus } from './event_bus';
import { useNotificationBarStore } from './stores/notificationBar';
import { hashStringToRgb, pageTitle } from './utils';

// the search bar runs Breser, so its help link points at the query language
// chapter of the Logdy docs
const BRESER_DOCS_URL = "https://logdy.dev/docs/breser/quick-start"

const store = useMainStore()

const table = ref<HTMLElement>()

const columns = ref<Column[]>([])
const traceResolution = ref<number>(20)
const searchbar = ref<string>("")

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

const shouldStickToBottom = () => {
  return table.value && (table.value.scrollTop + table.value.offsetHeight + 20) >= table.value.scrollHeight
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

const loadColumnsFromLayout = () => {
  columns.value = store.layout.columns.filter(col => !col.hidden)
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
const addColumnsFromWizard = (specs: Array<{ name: string, from: string, type: string }>) => {
  for (const spec of specs) {
    columnEdited(columnFromField(spec.from, (spec.type || "string") as ColumnType, spec.name))
  }
}

/** A load starts with a clean layout: the wizard's pick replaces every column
 *  (and carries the per-line parser for plain-text sources). */
const replaceColumnsFromWizard = (payload: { specs: Array<{ name: string, from: string, type: string }>, parser?: string }) => {
  for (const col of [...store.layout.columns]) {
    store.layout.removeColumn(col.id)
  }
  store.layout.parser = payload.parser && payload.parser.trim() ? { tsCode: payload.parser } : undefined
  // the raw line is always a column: the parser step is an addition, never a
  // replacement for seeing what was actually in the file
  store.layout.add({
    name: "raw",
    id: "new",
    width: 500,
    handlerTsCode: `(line: Message): CellHandler => {
    return { text: line.content || "-"}
}`,
  } as Column)
  for (const spec of payload.specs) {
    store.layout.add(columnFromField(spec.from, (spec.type || "string") as ColumnType, spec.name))
  }
  persistLayout()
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

const settingsUpdate = (settings: Settings) => {
  store.layout.settings = settings
  store.layout.processMiddlewareHandlers()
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

const loadDemoMode = () => {
  store.status = 'connected'

  demoSource = new DemoDataSource(
    () => store.layout.columns,
    () => store.layout.settings.correlationIdField,
    () => store.layout.settings.middlewares,
  )
  // two months of sample traffic, with a few incidents to look at
  demoSource.seed(store.demoContent === 'json')
  store.setDataSource(demoSource)

  const numPerSec = 2
  renderDemoMode()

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

const renderDemoMode = () => {
  store.layout = demo.getLayout(store.demoContent === 'json')
  store.layout.processMiddlewareHandlers()
  void render()
}


const updateSearchbar = () => {
  store.searchbar = searchbar.value
}

globalEventBus.on('searchbar-update', (value: string) => {
  store.searchbar = value
  searchbar.value = value
})

const clearSearchbar = () => {
  store.searchClear()
  searchbar.value = ""
}

/**
 * A drag across the timeline selects a timeframe; the store also zooms the chart
 * into it, so the next drag drills deeper instead of drawing over two months.
 */
const applyTimelineRange = (range: { from: number, to: number }) => {
  store.applyTimeframe(range)
  void store.loadFacets(true)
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
  if (store.demoMode) {
    loadDemoMode()
    loadAnalytics(true)
    await render()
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
    if (!shouldStickToBottom()) {
      store.stickedToBottom = false
    } else {
      store.stickedToBottom = true
    }

    recalcWindow()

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
    store.resetWindow()
    void store.loadPage()
    void store.loadFacets(true)
  })
  watch(() => store.facetSelectionSignature, () => {
    store.resetWindow()
    void store.loadPage()
    void store.loadFacets(true)
  })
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

  let from = Number.POSITIVE_INFINITY
  let to = Number.NEGATIVE_INFINITY

  for (const row of rows) {
    if (!row.msg.ts) {
      continue
    }
    from = Math.min(from, row.msg.ts)
    to = Math.max(to, row.msg.ts)
  }

  return Number.isFinite(from) ? { from, to, count: rows.length } : null
})

/** Keeps the viewport where it is when rows appear above or are trimmed. */
const applyShift = (shift: LoadShift | null) => {
  const el = table.value
  if (!shift || !el) {
    return
  }

  if (shift.addedAt === "top") {
    el.scrollTop += shift.added * ROW_HEIGHT
  }
  if (shift.droppedAt === "top") {
    el.scrollTop -= shift.dropped * ROW_HEIGHT
  }

  recalcWindow()
}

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
        percent: p && p.total > 0 ? Math.min(100, Math.round((p.scanned / p.total) * 100)) : 0,
      }
    })
})

/** How full the buffer's memory budget is. */
const bufferPercent = computed(() => {
  const stats = store.bufferStats
  if (!stats || stats.bytes_limit <= 0) {
    return 0
  }
  return Math.min(100, Math.round((stats.bytes / stats.bytes_limit) * 100))
})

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

const stickToBottom = () => {
  table.value!.scrollTop = table.value!.scrollHeight + 30
}

/** The thumb was dragged: read the window at that time and show it from its top. */
const jumpToWindow = async (cursorMs: number | null) => {
  await store.loadWindow(cursorMs)
  await nextTick()

  if (table.value) {
    table.value.scrollTop = 0
  }
  recalcWindow()
}



const changeDemoMode = (mode: "json" | "string") => {
  store.demoContent = mode
  renderDemoMode()
}

</script>

<template>
  <Modal @close="store.modalShow = ''" v-if="store.modalShow" :wide="store.modalShow == 'sources'">
    <AuthPrompt v-if="store.modalShow == 'auth'" @success="postAuth" />
    <Import v-if="store.modalShow == 'import'" :layout="(store.layout as Layout)" @layout-loaded="layoutLoaded" />
    <ExportLogs v-if="store.modalShow == 'export-logs'" :rows="store.rows" :visible-rows="store.displayRows"
      :layout="(store.layout as Layout)" />
    <DockerPicker v-if="store.modalShow == 'docker'" />
    <SourcesPicker v-if="store.modalShow == 'sources'" />
    <FeedbackModal v-if="store.modalShow == 'feedback'" />
  </Modal>
  <ContextMenu v-if="useContextMenuStore().display" />
  <Confirm />

  <SettingsDrawer v-if="store.settingsDrawer" @close="store.settingsDrawer = false" :layout="(store.layout as Layout)"
    @settings-update="settingsUpdate" />
  <UpdateBar v-if="useNotificationBarStore().display" />
  <DemoBar v-if="store.demoMode && !store.embedMode" @start="store.demoStatus = 'started'"
    @stop="store.demoStatus = 'stopped'" @mode="changeDemoMode" @add="addDemoData(100)" />
  <div class="shell"
    :class="{ 'demo': store.demoMode && !store.embedMode, embed: store.embedMode, 'update': useNotificationBarStore().display }">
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
        <input type="text" class="searchbar" id="searchbar-query" v-model="searchbar" @keyup.enter="updateSearchbar"
          placeholder="Type query, then hit 'Enter' (Breser syntax)" />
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
        <span class="search-error" v-if="store.searchbarValid.length > 0">Invalid search query: {{ store.searchbarValid
        }}.
          <br />
          <a :href="BRESER_DOCS_URL" target="_blank">Read the query syntax docs</a>
        </span>
        <span class="search-error" v-if="store.breserEvalError.length > 0" style="opacity:.85">
          Query could not be evaluated on every row: {{ store.breserEvalError }}
        </span>
      </div>
      <div class="end">
        <TopBar />
      </div>
    </div>
    <TimelineChart :histogram="store.histogram" :from="store.datepicker.from" :to="store.datepicker.to"
      :bucket-override="store.histogramBucketOverride" :zoomed="store.zoomedIn" :visible="visibleRange"
      :loading="store.histogramLoading"
      :window-count="store.facetRecords" :group-by="store.groupBy" :facet-names="Object.keys(store.facets)"
      :chart-height="store.chartHeight" @height="store.setChartHeight"
      @range="applyTimelineRange" @zoomout="store.zoomOut" @resetzoom="store.resetZoom" @bar="jumpToWindow"
      @width="store.setHistogramWidth" @buckets="store.setHistogramBucketOverride" @group="store.setGroupBy" />
    <div class="layout" @mouseup="endDragging">
      <div style="position: relative">
        <div class="left-col" :style="{ width: store.layout.settings.leftColWidth + 'px' }"
          :class="{ empty: leftColHidden }">
          <div style="position:absolute; right: 0; cursor: pointer;">
            <DoubleLeft v-if="!leftColHidden" style="height: 25px; width: 25px;" @click="toggleLeftCol" />
            <DoubleRight v-if="leftColHidden" style="height: 25px; width: 25px;" @click="toggleLeftCol" />
          </div>
          <template v-if="!leftColHidden">
            <div class="counter">
              <div class="buffer-stats" v-if="store.bufferStats"
                :title="'What the buffer holds in memory, and what it may hold'">
                <span class="buffer-stats-line">
                  {{ store.bufferStats.records.toLocaleString() }} records ·
                  {{ formatBytes(store.bufferStats.bytes) }}<template
                    v-if="store.bufferStats.bytes_limit > 0"> of {{ formatBytes(store.bufferStats.bytes_limit) }}</template><template
                    v-if="store.bufferStats.rss_bytes"> · process {{ formatBytes(store.bufferStats.rss_bytes) }}</template>
                </span>
                <div class="scan-progress-track buffer-stats-bar" v-if="store.bufferStats.bytes_limit > 0">
                  <div class="scan-progress-fill" :style="{ width: bufferPercent + '%' }"></div>
                </div>
              </div>
              <div class="scan-progress" v-for="op in activeOps" :key="op.name" :title="op.title">
                <div class="scan-progress-track">
                  <div class="scan-progress-fill" :style="{ width: op.percent + '%' }"></div>
                </div>
                <span class="scan-status">{{ op.label }}<template v-if="op.total > 0">
                    {{ op.scanned.toLocaleString() }} of {{ op.total.toLocaleString() }} lines</template><template
                    v-else-if="op.scanned > 0"> {{ op.scanned.toLocaleString() }} lines</template><template
                    v-if="op.matched > 0"> · {{ op.matched.toLocaleString() }} matches</template></span>
              </div>
              <div class="window-range" v-if="sourcesLoaded">{{ sourcesLoaded }}</div>
              <span class="scan-status" v-if="activeOps.length === 0"
                :title="`${store.displayRows.length} rows on screen`">{{ store.scanLabel }}</span>
              <div class="window-range dropped-note" v-if="store.droppedCount > 0"
                :title="'The buffer dropped its oldest records to stay within --buffer-size / --max-message-count'">
                {{ store.droppedCount.toLocaleString() }} oldest dropped · buffer full
              </div>
              <br />
              <button class="btn-sm" style="margin-top:4px" @click="store.modalShow = 'export-logs'">Export
                messages</button>
              <button class="btn-sm" style="margin-top:4px" @click="store.resetAllFiltersAndFacets()">Reset all
                filters</button>
              <div v-if="store.correlationFilter" class="alert alert-info"
                style="margin-top: 10px; margin:10px; font-size: 13px">
                Correlation filter active ({{ store.correlationFilter }})
                <br />
                Change resolution:
                <button class="btn-sm" @click="changeTraceResolution(1)">-</button>
                <button class="btn-sm" @click="changeTraceResolution(-1)">+</button>
                <br />
                <button class="btn-sm" style="margin-top:4px" @click="store.resetCorrelationFilter()">Reset correlation
                  filter</button>
              </div>
              <br />
              <span class="sort-label">Sort facets </span>
              <button class="btn-sm" @click="store.facetSort = 'label'"
                :disabled="store.facetSort === 'label'">Label</button>
              <button class="btn-sm" @click="store.facetSort = 'count'"
                :disabled="store.facetSort === 'count'">Count</button>
            </div>
            <FacetComponent :facets="store.facets" :sort="store.facetSort" />
          </template>
        </div>
      </div>

      <div>
        <div class="mid-col" :class="{ freeze: leftColHidden }" @mousedown="startDragging"></div>
      </div>
      <div class="right-col" ref="table">
        <div v-if="columns.length === 0" style="text-align: center; padding-top:100px; font-size: 20px;">

          <div v-if="useMainStore().status == 'not connected'" style="margin: 10px; padding: 5px;">Status: <strong>Not
              connected</strong></div>

          <template v-else>
            No columns yet — load your files in <strong>Log sources</strong> and pick the columns there<br />
            or <span class="clickable" @click="addRawColumn">add column with raw content now</span>.
          </template>
        </div>
        <template v-else>

          <div class="btn stick" @click="stickToBottom" :class="{ sticked: store.stickedToBottom }">
            <template v-if="!store.stickedToBottom">Stick to bottom</template>
            <template v-else>Sticked</template>
          </div>
          <table class="table" cellspacing="0" cellpadding="0" :data-rows="store.displayRows.length"
            :data-window="`${rowWindow.start}-${rowWindow.end}`">
            <tr>
              <th></th>
              <th v-for="col in columns" :style="{ width: col.width + 'px', cursor: 'auto' }" class="column-name"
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
              @click="store.openLogDrawer(row)" :style="(row.msg.style as StyleValue || {})">
              <td>
                <span class="mark" :class="{ active: row.starred }" @click.stop="store.toggleRowMark(row)">
                  ⬤
                </span>
              </td>
              <td class="cell" v-for="c, k2 in columns" :style="Object.assign(row.cells[k2].style as StyleValue || {},{
                  backgroundColor: (store.layout.settings.paintCorrelationIdCell && store.layout.settings.correlationIdField == c.name) ? hashStringToRgb(row.cells[k2].text||'', 40): ''
                } as StyleValue)"
                :class="{ 'cell-error': row.cells[k2].error }">
                <div v-if="row.cells[k2].allowHtmlInText" :style="{ width: columns[k2].width + 'px' }"
                  v-html="row.cells[k2].text !== undefined ? row.cells[k2].text : row.cells[k2].error || '&nbsp;'"
                  @contextmenu.prevent="useContextMenuStore().show($event, { type: 'cell', value: row.cells[k2].text, columnId: c.id, error: row.cells[k2].error })">
                </div>
                <div v-else :style="{ width: columns[k2].width + 'px' }"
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
      </div>
      <div class="drawer-col">
        <Drawer :row="store.drawer.row" :layout="(store.layout as Layout)" @close="store.closeLogDrawer"
            @add-column="addFieldColumn" @add-columns="addColumnsFromWizard" @replace-columns="replaceColumnsFromWizard" />
      </div>
    </div>
  </div>
</template>

<style scoped lang="scss"></style>
