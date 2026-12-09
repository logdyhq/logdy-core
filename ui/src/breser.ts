

let initialisation: Promise<void> | null = null

/**
 * Loads the query engine.
 *
 * Only demo mode needs it now: the process evaluates queries for the real UI, so
 * the 4MB wasm module is not shipped to users who have a backend. Calling it
 * more than once returns the same promise.
 */
export const BreserInit = async () => {
    if (initialisation) {
        return initialisation
    }

    initialisation = (async () => {
        //@ts-expect-error
        const go = new Go();
        const result = await WebAssembly.instantiateStreaming(fetch(window.location.pathname + "main.wasm"), go.importObject)
        go.run(result.instance)
    })()

    return initialisation
}

export const BreserSetQuery = (query: string): string | undefined => {
    console.log("Breser query:", query)
    // @ts-expect-error
    let error = GO_EXPR_setExpression(query)
    if (error && error.error) {
        console.log("Error while setting Breser query", error)
        return error.error
    }
}

export type BreserFilterResponse = {
    result?: boolean[]
    error?: string
    index?: number
}

export const BreserFilterData = (data: object[]): BreserFilterResponse => {
    //@ts-expect-error
    let res = GO_EXPR_runQuery(JSON.stringify(data)) as BreserFilterResponse
    return res
}

export type FilterableMessage = {
    content: string
    json_content?: unknown
    ts: number
    origin?: unknown
}

/**
 * The object a breser query is evaluated against.
 *
 * The JSON document is exposed under `data` (the documented root) *and* at the
 * top level, so `level == "error"` and `data.level == "error"` both work. The
 * docs demo uses the bare form, and someone who learns the syntax there must not
 * get an empty table here. Keys named raw, ts, origin or data always mean the
 * envelope, never a same-named log field.
 */
export const buildFilterObject = (message: FilterableMessage): Record<string, unknown> => {
    const object: Record<string, unknown> = {}
    const json = message.json_content

    if (json !== null && typeof json === "object" && !Array.isArray(json)) {
        Object.assign(object, json as Record<string, unknown>)
    }

    object.data = json
    object.raw = message.content
    object.ts = message.ts
    object.origin = message.origin

    return object
}

/** Builds the array payload `GO_EXPR_runQuery` expects. */
export const buildFilterPayload = (messages: FilterableMessage[]): Record<string, unknown>[] =>
    messages.map(buildFilterObject)

export type BreserFilterOutcome = {
    /** Set when the query failed while being evaluated (not a syntax error). */
    error?: string
    /** Indices of the matching records; undefined means "no usable result". */
    indices?: number[]
}

/**
 * Turns the raw result of the evaluation into something the table can apply.
 *
 * A query can parse and still fail at runtime (for example a function receiving
 * a field that does not exist). The response then carries only an `error` and
 * no `result`, which used to fall through the "result length" guard and leave
 * the table unfiltered without telling the user anything.
 */
export const interpretFilterResult = (
    res: BreserFilterResponse | undefined,
    length: number,
): BreserFilterOutcome => {
    if (!res) {
        return {}
    }

    if (res.error) {
        return { error: res.error }
    }

    if (!res.result || res.result.length !== length) {
        return {}
    }

    const indices: number[] = []
    res.result.forEach((matched, idx) => {
        if (matched) {
            indices.push(idx)
        }
    })

    return { indices }
}