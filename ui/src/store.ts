import { defineStore } from "pinia";
import { computed, ref, watch } from "vue";
import { storageApp } from "./storage";
import { background, logStorage } from "./log_storage";
import { FacetValues, Message, Row, TraceRow } from "./types";
import { Layout } from "./config";
import { useFilterStore } from "./stores/filter";
import { client } from "./api";
import { formatThousands } from "./utils";
import { SortPropName } from "./components/Facet.vue";
import { BreserFilterData, BreserSetQuery, buildFilterPayload, interpretFilterResult } from "./breser";
import moment from "moment";
import { rowMatchesSelectedFacets } from "./facets";

export interface Notification {
    id?: string;
    timeout?: number;
    msg: string;
    type?: "info" | "error" | "warning" | "success"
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

interface ReceiveCounters {
    MessageCount: number,
    MessagesToTail: number,
    LastDeliveredIdx: number
}

export const useMainStore = defineStore("main", () => {

    // `?demo` is what the readme documents; `?demo_mode` is the older spelling.
    // Both must work, and neither needs a value.
    const urlParams = new URLSearchParams(document.location.search)
    const demoMode = ref<boolean>(
        document.location.host.indexOf('demo.logdy.dev') >= 0 ||
        urlParams.has('demo_mode') ||
        urlParams.has('demo')
    )
    const demoStatus = ref<"started" | "stopped">("started")
    const demoContent = ref<"json" | "string">("json")

    const breserQuery = ref<string>("")
    // syntax errors invalidate the query (the table is emptied and the message is
    // shown); evaluation errors do not, because the query is valid and some rows
    // simply could not be evaluated
    const breserQueryError = ref<string>("")
    const breserEvalError = ref<string>("")
    const datepicker = ref<{ from: number, to: number }>({ from: 0, to: 0 })

    const confirmMsg = ref<string>("");
    const confirmShow = ref<boolean>(false);

    const status = ref<"connected" | "not connected">("not connected")
    const receiveStatus = ref<ReceiveStatus>(demoMode.value ? "following" : "paused")
    const receiveCounters = ref<ReceiveCounters>({ LastDeliveredIdx: 0, MessageCount: 0, MessagesToTail: 0 })
    const anotherTab = ref<boolean>(false)
    const modalShow = ref<"" | "auth" | "import" | "export-logs" | "load-logs" | "feedback" | "docker">("")
    const password = ref<string>("")
    const stickedToBottom = ref<boolean>(false)
    const rows = ref<Row[]>([])
    const rowsIds = ref<Record<string, boolean>>({})
    const facets = ref<FacetValues>({})
    const searchbar = ref<string>("")
    const settingsDrawer = ref<boolean>(false)
    const correlationFilter = ref<string>("")
    const tracesRows = ref<Record<string, TraceRow>>({})
    const facetSort = ref<SortPropName>("label")

    const initSettings = ref<InitSettings>()

    const drawer = ref<{
        row?: Row,
        idx?: number
    }>({})

    const layout = ref<Layout>(new Layout('main', { leftColWidth: 300, drawerColWidth: 900, maxMessages: 1000, middlewares: [], entriesOrder: 'desc' }))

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

    const datepickerLabel = computed(() => {
        if (datepicker.value.from <= 0 && datepicker.value.to <= 0) {
            return 'Set timeframe'
        }

        let from = moment(datepicker.value.from * 1000)
        let to = moment(datepicker.value.to * 1000)

        let start = from.format('MMM DD, HH:mmA')
        let until = from.format('MMM DD, HH:mmA')

        if (from.format('DD-MM-YYYY') === to.format('DD-MM-YYYY')) {
            start = from.format('MMM DD, HH:mmA')
            until = to.format('HH:mmA')
        }
        if (datepicker.value.to === 0) {
            until = 'now'
        }

        return `${start} - ${until}`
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

        if (!row.opened) {
            useFilterStore().changeFilter('read', 1)
            useFilterStore().changeFilter('unread', -1)
        }

        row.open = true;
        row.opened = true;
        drawer.value.row = row;
        background(logStorage.update(row.id, { id: row.id, message: row.msg, opened: true, starred: row.starred }))
    }

    const closeLogDrawer = () => {
        if (!drawer.value.row) {
            return
        }
        drawer.value.row.open = false
        drawer.value.row.opened = true;
        drawer.value.row = undefined
    }

    const toggleRowMark = (row: Row) => {
        row.starred = !row.starred
        useFilterStore().changeFilter('starred', row.starred ? 1 : -1)
        background(logStorage.update(row.id, { id: row.id, message: row.msg, opened: row.opened, starred: row.starred }))
    }

    const channel = new BroadcastChannel('tab-activity');

    setInterval(() => {
        channel.postMessage("ping")
    }, 5 * 1000)

    channel.addEventListener('message', (event) => {
        if (event.data === 'ping') {
            channel.postMessage('pong')
        }

        if (!anotherTab.value) {
            confirm("We have detected Logdy opened in another tab. Currently we do not support multiple tabs", () => {
                anotherTab.value = false
            })
        }
        anotherTab.value = true
    });

    const statusStr = computed(() => {
        if (receiveStatus.value === 'paused') {
            return `Paused at entry #${formatThousands(receiveCounters.value.LastDeliveredIdx + 1)} out of ${formatThousands(receiveCounters.value.MessageCount)
                } (${formatThousands(receiveCounters.value.MessageCount - receiveCounters.value.LastDeliveredIdx - 1)} not seen)`
        }
        if (receiveStatus.value.includes('following')) {
            return `Following real-time out of ${formatThousands(receiveCounters?.value.MessageCount)} entries`
        }
        return '-'
    })

    const filterCorrelated = (row: Message) => {
        if (!row.correlation_id) {
            return
        }
        filterCorrelatedId(row.correlation_id)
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
        useFilterStore().resetToggles()
        clearAllFacets()
    }

    const resetCorrelationFilter = () => {
        correlationFilter.value = ""
    }

    const changeReceiveStatus = async (status: ReceiveStatus) => {
        switch (status) {
            case 'following':
                await client.resume()
                receiveStatus.value = 'following';
                if (demoMode.value) {
                    demoStatus.value = 'started'
                }
                break;
            case 'following_cursor':
                await client.resumeFromCursor()
                receiveStatus.value = 'following_cursor';
                if (demoMode.value) {
                    demoStatus.value = 'started'
                }
                break;
            case 'paused':
                await client.pause()
                receiveStatus.value = 'paused';
                if (demoMode.value) {
                    demoStatus.value = 'stopped'
                }
                break;
        }
    }

    const clearAllRows = () => {
        rows.value = []
        facets.value = {}
        rowsIds.value = {}
        useFilterStore().reset()
        background(logStorage.removeAll())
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

    const isRecordJson = computed(() => {
        return rows.value[0] && rows.value[0].msg.is_json == true
    })

    const searchUsesBreser = computed(() => isRecordJson.value === true)

    const searchbarValid = computed(() => {
        if (searchUsesBreser.value) {
            return breserQueryError.value
        } else {
            try {
                new RegExp(searchbar.value, 'i')
                return ''
            } catch (e) {
                return (e as any).message
            }
        }
    })

    const displayRows = computed(() => {

        if (searchbarValid.value.length > 0) {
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

        let filters = useFilterStore().enabledFilters
        let fileOriginFilter = filters.filter(f => f.startsWith('origin_file_')).length > 0
        let portOriginFilter = filters.filter(f => f.startsWith('origin_port_')).length > 0
        let containerOriginFilter = filters.filter(f => f.startsWith('origin_container_')).length > 0
        let naOriginFilter = filters.filter(f => f.startsWith('origin_na')).length > 0
        let originFilter = filters.filter(f => f.startsWith('origin_')).length > 0

        let response = rows.value.filter(m => {
            let unixMessageTime = m.msg.ts / 1000
            if (datepicker.value.from > 0 && unixMessageTime < datepicker.value.from) {
                return false
            }

            if (datepicker.value.to > 0 && unixMessageTime > datepicker.value.to) {
                return false
            }
            return true
        }).filter((r) => {

            if (correlationFilter.value && correlationFilter.value != r.msg.correlation_id) {
                return false;
            }

            let ret = true
            if (filters.length > 0) {
                if (filters.includes('starred') && !r.starred) return false
                if (filters.includes('read') && !r.opened) return false
                if (filters.includes('unread') && r.opened) return false

                if (originFilter) {
                    if (fileOriginFilter && r.msg.origin?.file && filters.includes('origin_file_' + r.msg.origin?.file)) {
                        ret = true
                    } else if (portOriginFilter && r.msg.origin?.port && filters.includes('origin_port_' + r.msg.origin?.port)) {
                        ret = true
                    } else if (containerOriginFilter && r.msg.origin?.container && filters.includes('origin_container_' + r.msg.origin?.container)) {
                        ret = true
                    } else if (naOriginFilter && (!r.msg.origin?.file && !r.msg.origin?.port && !r.msg.origin?.container) && filters.includes('origin_na')) {
                        ret = true
                    } else {
                        ret = false
                    }
                }
            }
            if (!ret) {
                return ret
            }

            return rowMatchesSelectedFacets(r.facets, selectedFacets)
        }).filter(r => {
            if (breserQuery.value.length > 0) {
                return true
            }
            if (searchbar.value.length < 3) {
                return true
            }
            return (r.msg.content || "").search(new RegExp(searchbar.value, 'i')) >= 0
        })

        if (searchUsesBreser.value && breserQuery.value.length > 0) {
            const res = BreserFilterData(buildFilterPayload(response.map(row => row.msg)))
            const outcome = interpretFilterResult(res, response.length)

            if (outcome.error) {
                // a query that parses but fails while evaluating (e.g. a function
                // receiving a missing field) must be reported, not silently ignored
                breserEvalError.value = outcome.error
            } else if (outcome.indices) {
                const matches = new Set(outcome.indices)
                response = response.filter((_, idx) => matches.has(idx))
            }
        }

        // ordering applies to the rows that will actually be shown, filtered or not
        return layout.value.settings.entriesOrder === 'desc' ? response.reverse() : response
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

        if (!searchUsesBreser.value || !query.length) {
            breserQuery.value = ""
            return
        }

        const error = BreserSetQuery(query)
        if (error) {
            breserQueryError.value = error
            return
        }

        breserQuery.value = query
    }

    // also re-runs when the first row arrives: a query typed into an empty table
    // used to be parsed and then never applied
    watch([searchbar, searchUsesBreser], ([query]) => applySearchQuery(query))

    return {
        confirm,
        confirmShow,
        confirmMsg,
        confirmProcess,

        demoMode,
        demoStatus,
        demoContent,
        status,
        statusStr,

        getUpdate,

        receiveStatus,
        receiveCounters,
        changeReceiveStatus,

        initSettings,
        anotherTab,
        modalShow,

        setPassword,
        getPassword,

        stickedToBottom,

        clearAllRows,
        resetAllFiltersAndFacets,
        filterCorrelated,
        filterCorrelatedId,
        correlationFilter,
        resetCorrelationFilter,
        tracesRows,
        refeshFilterCorrelated,

        settingsDrawer,

        drawer,
        openLogDrawer,
        closeLogDrawer,

        layout,

        rows,
        rowsIds,
        clearRowIds,
        displayRows,

        facets,
        isFacetActive,
        clearFacet,
        searchbar,
        searchbarValid,
        breserEvalError,
        searchClear,

        toggleRowMark,
        facetSort,

        datepicker,
        datepickerLabel
    };
});