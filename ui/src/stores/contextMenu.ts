import { defineStore } from "pinia"
import { globalEventBus } from "../event_bus";
import { ref } from "vue";
import { useMainStore } from "../store";
import { attachRecord as attachCopilotRecord, setOpen as setCopilotOpen } from "../copilot/state";

interface Action {
    label: string
    fn: () => void
    disabled?: () => boolean
}

interface ActionColumnHeader {
    type: "column_header", name: string
}
interface ActionCell {
    type: "cell", value?: string, columnId: string, error?: string
}

type ActionRow = { type: "row", seq: number, correlationId?: string }
type ActionTypes = ActionColumnHeader | ActionCell | ActionRow


export const useContextMenuStore = defineStore("context_menu", () => {

    const show = (e: MouseEvent, type: ActionTypes) => {
        e.preventDefault();
        x.value = e.clientX + 1;
        y.value = e.clientY + 1;

        let layout = useMainStore().layout
        switch (type.type) {
            case "row": {
                if (type.seq) {
                    actions.value?.push({
                        label: "Show context",
                        fn: () => {
                            useMainStore().showContext(type.seq)
                            hide()
                        }
                    })
                }
                {
                    const row = type.seq ? useMainStore().displayRows.find(row => row.msg.seq === type.seq) : undefined
                    actions.value?.push({
                        label: "Ask copilot about this record",
                        fn: () => {
                            if (row && attachCopilotRecord(row.msg)) {
                                setCopilotOpen(true)
                            }
                            hide()
                        },
                        disabled: () => !row
                    })
                }
                if (type.correlationId) {
                    actions.value?.push({
                        label: "Display correlated lines",
                        fn: () => {
                            useMainStore().filterCorrelatedId(type.correlationId!)
                            hide()
                        }
                    })
                    const on = !!layout.settings.paintCorrelationRow
                    actions.value?.push({
                        label: on ? "Stop painting the whole lines" : "Paint the whole lines by correlation",
                        fn: () => {
                            layout.settings.paintCorrelationRow = !on
                            globalEventBus.emit('layout-changed')
                            hide()
                        }
                    })
                }
                break
            }
            case "cell":
                const column = layout.getColumn(type.columnId)
                if (column?.faceted && !type.error) {
                    let ff = useMainStore().facets[column.name].items.find(i => i.label == type.value)
                    let label = "Filter by facet"
                    if (ff?.selected) {
                        label = "Unfilter by facet"
                    }
                    actions.value?.push({
                        label,
                        fn: () => {
                            if (ff) {
                                ff.selected = !ff.selected
                            }
                            hide()
                        }
                    })
                }
                if (layout.settings.correlationIdField === column.name && type.value) {
                    actions.value?.push({
                        label: "Display correlated lines",
                        fn: () => {
                            useMainStore().filterCorrelatedId(type.value!)
                            hide()
                        }
                    })
                }
                /**
                 * The feature of filtering by value is currently disabled due to the fact that 
                 * we're unable to effectively trace the source field only by using name.
                 * It requires a bigger change in functionality where we select a field to display in the column
                 * by allowing to provide it as a string path ie. `field.foo.bar` would correspond to {field:{foo:{bar:"baz"}}}
                 * In addition it should be taken into account when the object is flatten to {"field.foo.bar": "baz"}
                 */
                // actions.value?.push({
                //     label: "Search by value",
                //     fn: () => {
                //         let v = type.value
                //         switch (typeof v) {
                //             case "string":
                //                 v = `"${v}"`
                //                 break
                //             case "number":
                //             case "boolean":
                //                 v = `${v}`
                //                 break
                //         }
                //         globalEventBus.emit('searchbar-update', `data.${column.name} == ${v}`)
                //         hide()
                //     }
                // })
                actions.value?.push({
                    label: "Copy value",
                    fn: () => {
                        let v = type.value || type.error
                        if (v) {
                            navigator.clipboard.writeText(v)
                        }
                        hide()
                    }
                })
                actions.value?.push({
                    label: "Copy column name",
                    fn: () => {
                        navigator.clipboard.writeText(column.name)
                        hide()
                    }
                })
                break
            case "column_header": {
                const named = layout.columns.find(c => c.name === type.name)
                const origins = ((useMainStore().facets as Record<string, any>)["origins"]?.items || [])
                    .filter((i: any) => i.selected).map((i: any) => i.label as string)
                if (named && origins.length > 0) {
                    actions.value?.push({
                        label: `Show this column only for ${origins.join(", ")}`,
                        fn: () => {
                            named.origins = origins
                            globalEventBus.emit('reload-columns')
                            globalEventBus.emit('layout-changed')
                            hide()
                        }
                    })
                }
                if (named && named.origins && named.origins.length > 0) {
                    actions.value?.push({
                        label: "Show this column for all origins",
                        fn: () => {
                            delete named.origins
                            globalEventBus.emit('reload-columns')
                            globalEventBus.emit('layout-changed')
                            hide()
                        }
                    })
                }
                actions.value?.push({
                    label: "Copy column name",
                    fn: () => {
                        navigator.clipboard.writeText(type.name)
                        hide()
                    }
                })
                actions.value?.push({
                    label: "Clear facet values",
                    fn: () => {
                        useMainStore().clearFacet(type.name)
                        hide()
                    },
                    disabled: () => !useMainStore().isFacetActive(type.name)
                })
                break
            }
        }

        display.value = true
    }

    const hide = () => {
        display.value = false
        actions.value = []
    }

    const display = ref<Boolean>(false)

    const x = ref<Number>()
    const y = ref<Number>()

    const actions = ref<Action[]>([])


    return {
        show,
        hide,
        x,
        y,
        display,
        actions
    };
});