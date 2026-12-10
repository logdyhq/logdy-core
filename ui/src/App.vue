<script setup lang="ts">
import { StyleValue, computed, onMounted, ref, watch } from 'vue';
import { Column, Settings } from "./types"
import { Layout } from "./config"
import { storageLayout } from "./storage"
import Drawer from "./components/Drawer.vue"
import SettingsDrawer from "./components/SettingsDrawer.vue"
import FacetComponent from "./components/Facet.vue"
import Filter from "./components/Filter.vue"
import Modal from "./components/Modal.vue"
import AuthPrompt from "./components/AuthPrompt.vue"
import DemoBar from "./components/DemoBar.vue"
import UpdateBar from "./components/UpdateBar.vue"
import Confirm from "./components/ConfirmModal.vue"
import FeedbackModal from "./components/FeedbackModal.vue"
import Import from "./components/Import.vue"
import DockerPicker from "./components/DockerPicker.vue"
import DoubleLeft from "./components/icon/DoubleLeft.vue"
import DoubleRight from "./components/icon/DoubleRight.vue"
import Flag from "./components/icon/Flag.vue"
import ArrowRightUp from "./components/icon/ArrowRightUp.vue"
import HideColumnIcon from "./components/HideColumnIcon.vue"
import FilterIcon from "./components/icon/Filter.vue"
import ExportLogs from "./components/ExportLogs.vue"
import ContextMenu from "./components/ContextMenu.vue";
import { useMainStore, InitSettings } from './store';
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
const sampleLineIndex = ref<number>(0)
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

const columnEdited = (col: Column) => {
  if (col.id === 'new') {
    store.layout.add(col)
  } else {
    store.layout.update(col)
  }
  storageLayout.update('main', store.layout as Layout)
  void render()
}

const layoutLoaded = (lt: Layout) => {
  store.layout = lt
  storageLayout.update('main', store.layout as Layout)
  void render()
}

const columnRemoved = (colId: string) => {
  store.layout.removeColumn(colId)
  storageLayout.update('main', store.layout as Layout)
  void render()
}

const settingsUpdate = (settings: Settings) => {
  store.layout.settings = settings
  store.layout.processMiddlewareHandlers()
  storageLayout.update('main', store.layout as Layout)
  void render()
}

const render = async () => {
  store.rows = []
  store.clearRowIds()
  store.facets = {}
  loadColumnsFromLayout()
  // the process owns the buffer: the table shows a window it produced
  await store.loadPage()
}

const connectToWs = () => {
  let wsProto = window.location.protocol === 'https:' ? 'wss' : 'ws'
  const endpoint = wsProto + '://' + window.location.host + window.location.pathname + 'ws'
  console.log("Connecting to WS", endpoint)
  const socket = new WebSocket(endpoint + '?password=' + store.getPassword());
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
    // from here on the table is a view over the process buffer
    store.setDataSource(new HttpDataSource(window.fetch.bind(window)))
    await initWs()
  }


  initKeyEventListeners()

  table.value?.addEventListener("scroll", () => {
    if (!shouldStickToBottom()) {
      store.stickedToBottom = false
    } else {
      store.stickedToBottom = true
    }

    // Paging is explicit: the load heads at both ends of the window ask for the
    // records beyond it, so a scroll never silently replaces what is on screen.
  })

  // a new query or a facet selection is a new window, not a local filter
  watch(() => store.searchbar, () => { store.resetWindow(); void store.loadPage() })
  watch(() => store.facetSelectionSignature, () => { store.resetWindow(); void store.loadPage() })
})

const postAuth = () => {
  store.modalShow = ""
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

const reorderColumns = (colId: string, diff: number) => {
  store.layout.move(colId, diff)
  void render()
}

const changePageSize = (event: Event) => {
  store.setPageSize(Number((event.target as HTMLSelectElement).value))
}

const stickToBottom = () => {
  table.value!.scrollTop = table.value!.scrollHeight + 30
}

const changeDemoMode = (mode: "json" | "string") => {
  store.demoContent = mode
  renderDemoMode()
}

const sampleLine = computed(() => {
  return store.rows && store.rows[sampleLineIndex.value] && store.rows[sampleLineIndex.value].msg
})

const updateSampleLine = () => {
  sampleLineIndex.value = Math.floor(Math.random() * store.rows.length)
}

</script>

<template>
  <Modal @close="store.modalShow = ''" v-if="store.modalShow">
    <AuthPrompt v-if="store.modalShow == 'auth'" @success="postAuth" />
    <Import v-if="store.modalShow == 'import'" :layout="(store.layout as Layout)" @layout-loaded="layoutLoaded" />
    <ExportLogs v-if="store.modalShow == 'export-logs'" :rows="store.rows" :visible-rows="store.displayRows"
      :layout="(store.layout as Layout)" />
    <DockerPicker v-if="store.modalShow == 'docker'" />
    <FeedbackModal v-if="store.modalShow == 'feedback'" />
  </Modal>
  <ContextMenu v-if="useContextMenuStore().display" />
  <Confirm />

  <SettingsDrawer v-if="store.settingsDrawer" @close="store.settingsDrawer = false" :layout="(store.layout as Layout)"
    @edit="columnEdited" @remove="columnRemoved" @move="reorderColumns" @settings-update="settingsUpdate"
    @update-sample-line="updateSampleLine" :sampleLine="sampleLine" />
  <UpdateBar v-if="useNotificationBarStore().display" />
  <DemoBar v-if="store.demoMode" @start="store.demoStatus = 'started'" @stop="store.demoStatus = 'stopped'"
    @mode="changeDemoMode" @add="addDemoData(100)" />
  <div :class="{ 'demo': store.demoMode, 'update': useNotificationBarStore().display }">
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
      :bucket-override="store.histogramBucketOverride" :zoomed="store.zoomedIn" :loaded="store.loadedWindow"
      :loaded-count="store.loadedCount" :cursor="store.loadCursor"
      @range="applyTimelineRange" @zoomout="store.zoomOut" @window="store.loadWindow"
      @width="store.setHistogramWidth" @buckets="store.setHistogramBucketOverride" />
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
              <span class="scan-status" :title="`${store.displayRows.length} rows on screen`">{{ store.scanLabel }}</span>
              <br />
              <label class="page-size" title="How many records a page holds">
                loaded
                <select :value="store.pageSize" @change="changePageSize">
                  <option v-for="size in store.PAGE_SIZES" :key="size" :value="size">{{ size.toLocaleString() }}</option>
                </select>
                records
              </label>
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
            <Filter />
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
            No columns defined, open <span class="clickable" @click="store.settingsDrawer = true">Settings</span> and
            add
            columns<br />
            or <span class="clickable" @click="addRawColumn">add column with raw content now</span>.
          </template>
        </div>
        <template v-else>
          <div class="load-more top" v-if="store.hasNewer" @click="store.loadNewer()">
            ▲ load newer
          </div>
          <div class="btn stick" @click="stickToBottom" :class="{ sticked: store.stickedToBottom }">
            <template v-if="!store.stickedToBottom">Stick to bottom</template>
            <template v-else>Sticked</template>
          </div>
          <table class="table" cellspacing="0" cellpadding="0">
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
            <tr class="row" :class="{ opened: row.opened, open: row.open }" v-for="row in store.displayRows"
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
          </table>
          <div class="load-more bottom" v-if="store.hasOlder" @click="store.loadOlder()">
            ▼ load older
          </div>
        </template>
      </div>
      <div class="drawer-col">
        <Drawer :row="store.drawer.row" :layout="(store.layout as Layout)" @close="store.closeLogDrawer" />
      </div>
    </div>
  </div>
</template>

<style scoped lang="scss"></style>
