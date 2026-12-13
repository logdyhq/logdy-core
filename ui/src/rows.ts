import type { CellHandlerWithError, Column, Facet, Message, Middleware } from "./types"
import { uniqueFacets } from "./facets"
import moment from "moment"

/** The declarative column types: what the extractor renders. */
export type ColumnType = "string" | "number" | "bool" | "timestamp"

/**
 * Builds a table column out of a JSON field path ("context.operationName").
 *
 * The column is declarative — a path and a type, no generated JavaScript —
 * so the process extracts it with a lookup instead of a JS call per record,
 * and the drawer can emit it with the type the field's values show. It is
 * returned in "new" shape so the layout's add() assigns the id and persists
 * it like any column created in the settings drawer.
 */
export const columnFromField = (path: string, type: ColumnType = "string", name?: string): Column => {
    return {
        id: "new",
        name: name || path,
        width: 160,
        from: path,
        type,
    }
}

/** Resolves a dotted path against a decoded JSON value. */
const resolvePath = (value: any, segments: string[]): { found: boolean, value: any } => {
    let current = value
    for (const segment of segments) {
        if (current === null || current === undefined || typeof current !== "object") {
            return { found: false, value: undefined }
        }
        if (Array.isArray(current)) {
            const index = Number(segment)
            if (!Number.isInteger(index) || index < 0 || index >= current.length) {
                return { found: false, value: undefined }
            }
            current = current[index]
        } else if (segment in current) {
            current = current[segment]
        } else {
            return { found: false, value: undefined }
        }
    }
    return { found: true, value: current }
}

/**
 * Extracts one declarative column cell from a message: the JSON path walked
 * with the declared type. The process does the same thing server-side; this
 * mirror exists for the demo rows and for cells a running process did not
 * render (an older binary, say).
 */
export const extractCell = (column: Column, msg: Message): CellHandlerWithError => {
    const segments = (column.from || "").split(".").filter(segment => segment !== "")
    const { found, value } = resolvePath(msg.json_content, segments)
    if (!found || value === null || value === undefined) {
        return { text: "" }
    }

    try {
        switch (column.type || "string") {
            case "number": {
                const n = typeof value === "number" ? value : Number(String(value).trim())
                if (Number.isNaN(n)) {
                    return { error: `not a number: ${value}`, text: "" }
                }
                return { text: String(n) }
            }
            case "bool": {
                if (typeof value === "boolean") {
                    return { text: String(value) }
                }
                const b = String(value).trim().toLowerCase()
                if (b === "true" || b === "false") {
                    return { text: b }
                }
                return { error: `not a bool: ${value}`, text: "" }
            }
            case "timestamp": {
                const date = typeof value === "number"
                    ? new Date(value > 1e12 ? value : value * 1000)
                    : new Date(value)
                if (Number.isNaN(date.getTime())) {
                    return { error: `unrecognised date: ${value}`, text: "" }
                }
                return { text: moment(date).format("YYYY-MM-DD HH:mm:ss") }
            }
            default:
                return { text: typeof value === "object" ? JSON.stringify(value) : String(value) }
        }
    } catch (e) {
        return { error: String(e), text: "" }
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

    // a declarative column needs no JavaScript at all
    if (column.from) {
        const cell = extractCell(column, msg)
        if (cell.error === undefined && column.faceted && cell.text !== undefined) {
            cell.facets = (cell.facets || []).concat({ name: column.name, value: cell.text })
        }
        return cell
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
