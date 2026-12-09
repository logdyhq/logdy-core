import type { CellHandlerWithError, Column, Facet, Message } from "./types"
import { uniqueFacets } from "./facets"

/**
 * Runs a column handler against a message. Handlers come from user provided
 * TypeScript, so anything thrown here must be contained: a broken handler
 * should mark its own cell as errored instead of dropping the whole log line.
 */
export const runColumnHandler = (column: Column, msg: Message): CellHandlerWithError => {
    // The Logdy process compiles the layout columns and sends the rendered cell
    // with every message. When it did, render that: running the handler here as
    // well would be a second implementation of the same layout.
    const rendered = msg.columns?.[column.id]
    if (rendered) {
        return rendered
    }

    try {
        const handler = column.handler!(msg)

        if (column.faceted && handler.text !== undefined) {
            handler.facets = (handler.facets || [])
            handler.facets.push({
                name: column.name,
                value: handler.text
            })
        }

        return handler
    } catch (e) {
        console.log("Error while running handler", { message: msg, error: e })
        return { text: "error" }
    }
}

export type RowContent = {
    /** Cells of the columns that are visible in the table, in layout order. */
    cells: CellHandlerWithError[]
    /** Cells of the hidden columns, shown in the drawer as "non-table fields". */
    fields: CellHandlerWithError[]
    /** All facets produced by this row, de-duplicated. */
    facets: Facet[]
    /**
     * Value of the configured correlation column. It is resolved by column name
     * (`settings.correlationIdField`), not by position in the visible columns,
     * because hiding a column shifts those positions (see #113).
     */
    correlationId?: string
}

/**
 * Builds everything a table row needs from a single message.
 *
 * Every column handler runs exactly once, which also means a hidden column
 * keeps its `isJson`/`error` metadata when it is rendered in the drawer.
 */
export const buildRowContent = (
    columns: Column[],
    msg: Message,
    correlationIdField?: string,
): RowContent => {
    const cells: CellHandlerWithError[] = []
    const fields: CellHandlerWithError[] = []
    let correlationId: string | undefined

    for (const column of columns) {
        const handler = runColumnHandler(column, msg)

        if (correlationIdField !== undefined && column.name === correlationIdField) {
            correlationId = handler.text
        }

        if (column.hidden) {
            fields.push(handler)
        } else {
            cells.push(handler)
        }
    }

    const facets = uniqueFacets(
        cells
            .map(c => c.facets || [])
            .flat()
            .concat(fields.map(c => c.facets || []).flat())
    )

    return { cells, fields, facets, correlationId }
}
