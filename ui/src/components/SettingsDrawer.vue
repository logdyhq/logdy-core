<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from "vue";
import { Layout } from "../config"
import * as monaco from 'monaco-editor';

import jsWorker from 'monaco-editor/esm/vs/language/typescript/ts.worker?worker';
import editorWorker from 'monaco-editor/esm/vs/editor/editor.worker?worker';
import { Settings, Middleware } from "../types";
import { momentdts } from "../moment.lib.ts";
import { LIB_ES5_D_LIB } from "../lib_es5";
import { LIB_ES2015_PROMISE_LIB } from "../lib_es2015.promise";
import { LIB_ES5_CORE_LIB } from "../lib_es2015_core";
import { useMainStore } from "../store";
import { themeHandler } from "../theme.ts";
import Sun from "./icon/Sun.vue";
import Moon from "./icon/Moon.vue";

self.MonacoEnvironment = {
    getWorker: function (_, label) {
        switch (label) {
            case 'typescript':
            case 'javascript':
                //@ts-expect-error
                return jsWorker();
            default:
                //@ts-expect-error
                return editorWorker();
        }
    }
};

const EMPTY_MIDDLEWARE = `(line: Message): Message | void => {
    return line;
}`

const LIBS = `
type Message = {
    /**
     * Whether a log was produced as STDOUT (=1) or STDERR (=2)
     */
    log_type: number,
    /**
     * Raw content of the log line
     */
    content: string,
    /**
     * If the content is in json format, 
     * this field will be automatically populated with the parsed value
     */
    json_content?: any,
    /**
     * Specifies whether the 'content' field is in json format
     */
    is_json: boolean,
    /**
     * A UNIX timestamp in milliseconds for when the message was received by Logdy
     */
    ts: number,
    /**
     * A numerical key by which all of the messages will be ordered. Setting this key is useful
     * when you're dealing with multiple sources of logs and want them ordered, 
     * for example by the timestamp, then you can assign the timestamp value as this key.
     */
    order_key?: number,
    /**
     * Specifies the origin of the message
     */
     origin?: {
        /**
         * Origin port number
         */
        port: string
        /**
         * Origin file name with path
         */
        file: string,
        /**
         * Origin of the message coming from the API
         */
        api_source: string
    },
    /** 
     * Special styles that will be applied to entire row
     * of the table. For example { "background": "red" }, will make the whole row
     * background red.
     */
    style?: object,
    /**
     * A correlation identifier used to trace log messages that belongs to the same transaction 
     * (chain of requests between components within a system).
     */
    correlation_id?: string,
    /**
     * This object can be filled with values that represent timings 
     * of the event represented by the particular log line.
     * All of the value must be positive numbers. 
     * There is no defined unit.
     */
    timing?: {
        /**
         * Represents a start of the event
        */
        start: number,
        /**
         * Represents an end of the event
        */
        end?: number,
        /**
         * Represents a duration of the event. In case an 'end' is present
         * this field will be ignored.
        */
        duration?: number,
        /**
         * The message to present when hovering over block in trace view
         */
        label?: string,
        /**
         * Styles to be applied to a particular trace
         */
        style?: {
            /**
             * Background style
             */
            backgroundColor?: string,
            /**
             * Border style
             */
            border?: string,
            /**
             * Font color
             */
            color?: string,
        },
    }
}

type CellHandler = {
    /**
     * The value that will be presented in the table cell or log drawer
     */
    text: string,
    /**
     * Whether the value is in JSON format
     * if so, a better formatting will be applied in the Log drawer
     */
    isJson?: boolean,
    /** 
     * Special styles that will be applied to a particular cell
     * in the table. For example { "background": "red" }, will make the cell
     * background red.
     */
    style?: object,
    /**
     * A list of Facets that for a particular line
     */
    facets?: Facet[],
    /**
     * Whether 'text' is allowed to contain HTML tags.
     * Setting it to 'true' is danger since the string will be interpreted as HTML
     * and opens a vulnerability for XSS attacks.
     */
    allowHtmlInText?: boolean
}

type Facet = {
    /**
     * A facet name, will be used to group values under same label
     */
    name: string,
    /**
     * A facet value, will be used to automatically build filters
     */
    value: string
}
`

let editorMiddleware: monaco.editor.IStandaloneCodeEditor;
const settingsChanged = ref<boolean>(false)
let models: Record<string, monaco.editor.ITextModel> = {};

let selectedMiddleware = ref<Middleware>()
let settings = ref<Settings>({ leftColWidth: 200, drawerColWidth: 900, maxMessages: 1000, middlewares: [], entriesOrder: "desc"})
let saveSettingsError = ref<string | null>(null)

const props = defineProps<{
    layout: Layout,
}>()

const emit = defineEmits<{
    (e: 'close'): void
    (e: 'settings-update', settings: Settings): void
}>()

const createEditor = (elId: string): monaco.editor.IStandaloneCodeEditor => {
    monaco.languages.typescript.typescriptDefaults.setCompilerOptions({
        target: monaco.languages.typescript.ScriptTarget.ES2015,
        noLib: true,
    });
    const libUri = 'ts:lib.d.ts'

    monaco.languages.typescript.typescriptDefaults.addExtraLib(LIBS, libUri)

    monaco.languages.typescript.typescriptDefaults.addExtraLib(LIB_ES5_D_LIB, "ts:filename/facts.d.ts");
    monaco.languages.typescript.typescriptDefaults.addExtraLib(LIB_ES5_CORE_LIB, "ts:filename/es2015.core.d.ts");
    monaco.languages.typescript.typescriptDefaults.addExtraLib(LIB_ES2015_PROMISE_LIB, "ts:filename/es2015.promise.d.ts");

    monaco.languages.typescript.typescriptDefaults.addExtraLib(momentdts, 'ts:moment.d.ts')
    let uri = monaco.Uri.parse(libUri)
    if (!monaco.editor.getModel(uri)) {
        monaco.editor.createModel(LIBS, "typescript", uri);
    }

    return monaco.editor.create(document.getElementById(elId)!, {
        theme: 'vs-dark',
        automaticLayout: true,
        minimap: { enabled: false },
    });
}

onMounted(() => {
    editorMiddleware = createEditor('middleware-editor')

    cancelSettings()

    watch(() => settings.value.maxMessages, () => {
        settingsChanged.value = true
    })
    watch(() => settings.value.entriesOrder, () => {
        settingsChanged.value = true
    })
    watch(() => settings.value.middlewares, () => {
        settingsChanged.value = true
    })
    watch(() => settings.value.paintCorrelationIdCell, () => {
        settingsChanged.value = true
    })
    watch(() => settings.value.correlationIdField, () => {
        settingsChanged.value = true
    })
})

onUnmounted(() => {
    monaco.editor.getModels().forEach(m => {
        m.dispose()
    })
})

const saveSettings = () => {
    emit('settings-update', { ...settings.value! })
    settingsChanged.value = false
}
const saveSettingsAndClose = () => {
    emit('settings-update', { ...settings.value! })
    emit('close')
}

const cancelSettings = () => {
    cancelMiddleware()
    settings.value = JSON.parse(JSON.stringify(props.layout.settings))
    setTimeout(() => { settingsChanged.value = false }, 10)
}

const loadModel = (editor: monaco.editor.IStandaloneCodeEditor, model: monaco.editor.ITextModel, elId: string) => {
    editor.setModel(model)
    const lc = model.getLineCount()
    let newh = (lc > 20 ? 20 : lc) * 18
    editor.layout({
        width: document.getElementById(elId)!.clientWidth,
        height: newh
    })
    editor.getAction('editor.action.formatDocument')!.run();

    editor.getModel()?.onDidChangeContent(_ => {
        const lc = model.getLineCount()
        let newh = (lc > 20 ? 20 : lc) * 18
        editor.layout({
            width: document.getElementById(elId)!.clientWidth,
            height: newh
        })
    })
}

const editMiddleware = (id: string) => {
    saveSettingsError.value=null
    let m = settings.value.middlewares.find(m => m.id === id)
    if (!m) {
        throw new Error('Not found')
    }
    selectedMiddleware.value = { ...m }
    if (!models[id]) {
        models[id] = monaco.editor.createModel(m?.handlerTsCode!, "typescript", monaco.Uri.parse("ts:" + id + ".ts"))
    } else {
        models[id].setValue(m?.handlerTsCode!)
    }
    loadModel(editorMiddleware, models[id], 'middleware-editor')
}

const removeMiddleware = (mid: string) => {
    settingsChanged.value = true
    delete models[mid]
    let idx = settings.value.middlewares.findIndex(m => m.id === mid)

    settings.value.middlewares.splice(idx, 1)
}

const saveMiddleware = () => {
    let uri = monaco.Uri.parse("ts:" + selectedMiddleware.value!.id + ".ts")
    let markers = monaco.editor.getModelMarkers({ resource: uri }).filter(m=>m.severity === monaco.MarkerSeverity.Error)

    if (markers.length > 0) {
        saveSettingsError.value = "error"
        return
    } else {
        saveSettingsError.value = null
    }

    selectedMiddleware.value!.handlerTsCode = monaco.editor.getModels().find(m => {
        return m.uri.toString() === uri.toString()
    })!.getValue()
    settingsChanged.value = true

    let idx = settings.value.middlewares.findIndex(m => m.id === selectedMiddleware.value?.id)

    if (idx >= 0) {
        settings.value.middlewares[idx] = { ...selectedMiddleware.value! }
    } else {
        settings.value.middlewares.push({ ...selectedMiddleware.value! })
    }
    cancelMiddleware()
}

const cancelMiddleware = () => {
    selectedMiddleware.value = undefined
}
const addMiddleware = () => {
    saveSettingsError.value=null
    let id = "m_" + Math.random().toString().substring(2, 8)
    selectedMiddleware.value = {
        id,
        name: "",
        handlerTsCode: ""
    }

    if (!models[id]) {
        models[id] = monaco.editor.createModel(EMPTY_MIDDLEWARE, "typescript", monaco.Uri.parse("ts:" + id + ".ts"))
    }

    loadModel(editorMiddleware, models[id], 'middleware-editor')
}

</script>

<template>
    <div class="drawer">
        <div class="inner-drawer">
            <div class="header">
                <button class="btn" @click="useMainStore().modalShow = 'import'">Export / import settings and columns</button>
                <button class="btn" @click="themeHandler.toggleTheme()">
                    <Sun v-if="themeHandler.theme.value === 'dark'" />
                    <Moon v-if="themeHandler.theme.value === 'light'" />
                </button>
                <button :disabled="settingsChanged" @click="$emit('close')"
                    v-tooltip="settingsChanged ? 'Save or discard settings first' : null">Close</button>
            </div>

            <div class="settings" v-if="settings">
                <h2>Preferences
                </h2>
                <div class="block">
                    Order of entries
                    <button class="btn-sm" :disabled="settings.entriesOrder === 'desc'"
                        @click="settings.entriesOrder = 'desc'">Newest at the top</button>
                    <button class="btn-sm" :disabled="settings.entriesOrder === 'asc'"
                        @click="settings.entriesOrder = 'asc'">Newest at the bottom</button>
                    </div>
                    <div class="block">
                        Selected "correlation id" column
                        <select v-model="settings.correlationIdField">
                            <option :value="''"></option>
                            <option v-for="col in layout.columns" :id="'container_' + col.name">{{col.name}}</option>
                        </select>
                    </div>
                    <div class="block">
                        Paint the same "correlation id" cells
                        <button class="btn-sm" :disabled="settings.paintCorrelationIdCell"
                            @click="settings.paintCorrelationIdCell = true">Enabled</button>
                        <button class="btn-sm" :disabled="!settings.paintCorrelationIdCell"
                            @click="settings.paintCorrelationIdCell = false">Disabled</button>
                </div>
                <div class="block">
                    <div>Maximum number of log messages stored in the browser</div>
                    <div>
                        <input class="input" v-model="settings.maxMessages" type="number" />
                    </div>
                </div>
                <div class="block" style="margin-top: 10px">
                    <span>Middlewares <button class="btn-sm" @click="addMiddleware">Add</button></span>
                    <div v-for="m in settings.middlewares" style="margin:10px 0">
                        {{ m.name }}
                        <button @click="editMiddleware(m.id)" class="btn-sm">Edit</button>
                        <button @click="removeMiddleware(m.id)" class="btn-sm btn-danger">Remove</button>
                    </div>
                    <div v-if="selectedMiddleware">
                        <div>Name</div>
                        <div>
                            <input class="input" v-model="selectedMiddleware.name" type="text" />
                        </div>
                    </div>
                    <div style="margin:10px 0;" :style="{ 'display': !selectedMiddleware ? 'none' : 'block' }"
                        id="middleware-editor"></div>
                    <div v-if="selectedMiddleware">
                        <div v-if="saveSettingsError" class="save-error error-bg" style="margin-bottom: 10px">Looks like
                            there
                            are errors in the code,
                            please check
                            the editor
                            hints. {{saveSettingsError}}</div>
                        <button @click="saveMiddleware" :disabled="!selectedMiddleware.name" class="btn-sm">Save middleware</button>
                        <button @click="cancelMiddleware" class="btn-sm">Cancel</button>
                    </div>

                </div>
                <div class="buttons">
                    <button :disabled="!settingsChanged" class="btn-sm" :class="{ success: settingsChanged }"
                        @click="saveSettings">Save</button>
                    <button :disabled="!settingsChanged" class="btn-sm" :class="{ success: settingsChanged }"
                        @click="saveSettingsAndClose">Save & close</button>
                    <button :disabled="!settingsChanged" @click="cancelSettings" class="btn-sm">Cancel</button>
                </div>
                <hr />
            </div>
        </div>
    </div>
</template>

<style scoped lang="scss">
hr {
    opacity: 0.1;
}

.drawer {
    position: fixed;
    top: 12px;
    right: 12px;
    bottom: 12px;
    width: min(900px, calc(100vw - 24px));
    display: flex;
    flex-direction: column;
    background: var(--hl-bg);
    border: 1px solid var(--hl-bg3);
    border-radius: 14px;
    box-shadow: 0 24px 64px rgba(0, 0, 0, .45), 0 2px 10px rgba(0, 0, 0, .25);
    z-index: 999;
    padding: 20px 24px;

    h4 {
        margin: 2px 0 8px;
    }


    .settings {
        select{
            font-family: 'Roboto mono', sans-serif;
            font-size: 12px;
            padding:4px;
        }
        
        .save-error {
            padding: 10px;
        }

        .buttons {
            margin-top: 12px;
            background: color-mix(in srgb, var(--hl-bg2) 35%, transparent);
            border-radius: 10px;
            padding: 12px;
            text-align: right;

            button {
                font-size: 13px;
                margin-right: 5px;
            }

            .success {
                background-color: rgb(53, 182, 70);
            }
        }

        .block {
            border-bottom: 1px solid var(--hl-bg);
            padding-bottom: 10px;
            margin-bottom: 10px;
        }
    }

    .column-edit {
        button {
            margin-right: 5px;
        }

    }

    .input {
        font-family: 'Roboto mono', sans-serif;
        font-size: 12px;
        padding: 5px;
        width: 100%;
        -webkit-box-sizing: border-box;
        -moz-box-sizing: border-box;
        -o-box-sizing: border-box;
        -ms-box-sizing: border-box;
        box-sizing: border-box;
    }

    .col-row {
        display: flex;

        .name {
            width: 200px;
            text-overflow: ellipsis;
            overflow: hidden;
            white-space: nowrap;
        }
    }

    .inner-drawer {
        flex: 1;
        margin-top: 12px;
        min-height: 0;
        overflow-y: auto;

        .header {
            display: flex;
            align-items: center;
            justify-content: flex-end;
            gap: 8px;
            width: 100%;
        }
    }

    pre {
        margin: 6px 0;
        background: var(--hl-bg2);
        padding: 10px;
        white-space: pre-wrap;
    }

}

.btn-sm {
    padding: 5px 9px;
    margin-right: 4px;
    border-radius: 6px;
    font-size: 12px;

    &.active {
        color: rgba(255, 255, 255, .3)
    }

    &.grey {
        color: rgba(255, 255, 255, .5)
    }
}
</style>