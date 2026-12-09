

export const BreserInit = async () => {
    //@ts-expect-error
    const go = new Go();
    const result = await WebAssembly.instantiateStreaming(fetch(window.location.pathname + "main.wasm"), go.importObject)
    go.run(result.instance)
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