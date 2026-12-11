import type { CellHandlerWithError, Column, Facet, Message, Middleware } from "./types"
import { uniqueFacets } from "./facets"

/**
 * Builds a table column out of a JSON field path ("context.operationName").
 *
 * The generated handler reads the path from line.json_content with optional
 * bracket access — every segment is JSON.stringify'd, so keys with quotes or
 * spaces are safe — and renders what it finds: nothing for null/undefined,
 * compact JSON for objects and arrays, String() for the rest. The column is
 * returned in "new" shape so the layout's add() assigns the id, compiles the
 * handler and persists it like any column created in the settings drawer.
 */
export const columnFromField = (path: string): Column => {
    const segments = path.split(".").filter(segment => segment !== "")
    const accessor = segments.map(segment => `?.[${JSON.stringify(segment)}]`).join("")

    return {
        id: "new",
        name: path,
        width: 160,
        handlerTsCode: `(line: Message): CellHandler => {
    const value = (line.json_content as any)${accessor}
    if (value === null || value === undefined) {
        return { text: "" }
    }
    if (typeof value === "object") {
        return { text: JSON.stringify(value) }
    }
    return { text: String(value) }
}`,
    }
}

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

/**
 * Runs the layout middlewares over one message. A middleware that returns
 * nothing drops the message, which is how filtering middlewares are written.
 */
export const runMiddlewares = (msg: Message, middlewares: Middleware[]): Message | undefined => {
    for (const middleware of middlewares) {
        const result = middleware.handler!(msg)
        if (result == null) {
            return undefined
        }
        msg = result
    }

    return msg
}

/**
 * Applies the middlewares unless the Logdy process already did.
 *
 * The process applies the layout middlewares before buffering and says so in
 * /api/status. When the UI runs without a backend (demo mode) or against one
 * that predates the flag, the browser has to do it instead — applying them in
 * both places would transform every line twice.
 */
export const applyMiddlewares = (
    messages: Message[],
    middlewares: Middleware[],
    serverApplied?: boolean,
): Message[] => {
    if (serverApplied) {
        return messages
    }

    return messages
        .map(message => runMiddlewares(message, middlewares))
        .filter((message): message is Message => message != null)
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
