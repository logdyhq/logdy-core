import { Layout } from "./config"
import { storageLayout } from "./storage"
import { useMainStore } from "./store"


export const startDragging = () => {
    document.getElementById("app")?.classList.add('noselect')
    document.addEventListener('mousemove', handleDragging)
}

export const startDraggingDrawer = () => {
    document.getElementById("app")?.classList.add('noselect')
    document.addEventListener('mousemove', handleDraggingDrawer)
}

export const startColumnDragging = (colId: string) => {
    document.getElementById("app")?.classList.add('noselect')

    // A column without a stored width is drawn at its content width. Start the
    // drag from that number: falling back to 150 on the first move made the
    // column jump narrower while the edge was being dragged right.
    const store = useMainStore()
    const col = store.layout.getColumn(colId)
    if (col && (!col.width || col.width === 'max')) {
        const th = document.querySelector(`th.column-name[data-col-id="${colId}"]`) as HTMLElement | null
        if (th) {
            const style = getComputedStyle(th)
            const drawn = th.getBoundingClientRect().width
                - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight)
            if (drawn > 0) {
                col.width = Math.round(drawn)
                store.layout.update(col)
            }
        }
    }

    const signal = new AbortController()
    document.addEventListener('mousemove', (e: MouseEvent) => {
        handleColumnDragging(colId, e)
    }, { signal: signal.signal })

    document.addEventListener('mouseup', () => {
        signal.abort()

        storageLayout.update('main', useMainStore().layout as Layout)
    }, { once: true })
}

export const endDragging = () => {
    document.getElementById("app")?.classList.remove('noselect')
    document.removeEventListener('mousemove', handleDragging)
    document.removeEventListener('mousemove', handleDraggingDrawer)

    storageLayout.update('main', useMainStore().layout as Layout)
}

export const handleColumnDragging = (colId: string, e: MouseEvent) => {
    let col = useMainStore().layout.getColumn(colId)
    if (!col.width || col.width === 'max') {
        // a "max" column is drawn at the width the table gave it: drag from
        // there rather than jump to 150
        const th = document.querySelector(`th.column-name[data-col-id="${colId}"]`) as HTMLElement | null
        const drawn = th ? th.getBoundingClientRect().width : 0
        col.width = drawn > 40 ? Math.round(drawn) : 150
    }
    col.width += e.movementX
    if (col.width <= 40) {
        col.width = 40
        return
    }
    useMainStore().layout.update(col)
}

export const handleDragging = (e: MouseEvent) => {
    useMainStore().layout.settings.leftColWidth += (e.movementX)
}

export const handleDraggingDrawer = (e: MouseEvent) => {
    useMainStore().layout.settings.drawerColWidth -= (e.movementX)
}