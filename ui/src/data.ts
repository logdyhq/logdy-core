import type { Message } from "./types"

/**
 * One page of records as the backend sees them.
 *
 * The UI keeps no buffer of its own: every render is a window the backend
 * produced for the current query, with facets counted over the records that
 * query matched. Paging is explicit (before/after a sequence number), so a
 * window never grows without bound.
 */
/** Progress of one heavy backend walk (records / facets / histogram). */
export type ScanStatus = {
    running: boolean
    total: number
    scanned: number
    matched: number
    elapsed_ms: number
}

/** Buffer statistics: what the process holds and what it may hold. */
export type BufferStats = {
    records: number
    bytes: number
    records_limit: number
    bytes_limit: number
    dropped_total: number
    /** process resident memory in bytes (0 where unavailable) */
    rss_bytes?: number,
}

export type RecordsPage = {
    /** Records the buffer evicted to stay within its budgets. */
    dropped?: number,
    items: Message[]
    /** Facet values by facet name, already sorted by count. */
    facets: Record<string, FacetCount[]>
    /** How many matching records the facet counts cover. */
    facetRecords: number
    /** Oldest and newest buffered sequence numbers, for paging decisions. */
    firstSeq: number
    lastSeq: number
    hasMoreBefore: boolean
    hasMoreAfter: boolean
    scanned: number
    /** How long the read took, in milliseconds (the scan plus the query on it). */
    elapsedMs?: number
    truncated: boolean
}

export type FacetCount = {
    value: string
    count: number
}

/**
 * The distribution of matching records over time, as the process computed it
 * over its whole buffer. The chart draws it and lets the user drag a range out
 * of it, so the range covers every record, not just the page on screen.
 */
/** One facet value's share of the chart, for stacked bars. */
export type HistogramGroup = {
    value: string
    total: number
    counts: number[]
}

export type Histogram = {
    firstTs: number
    lastTs: number
    bucketMs: number
    counts: number[]
    matched: number
    scanned: number
    truncated: boolean
    /** The facet the bars are split by, empty when there is one series. */
    group: string
    /** The series, biggest first. Empty when the chart is not grouped. */
    groups: HistogramGroup[]
}

/** One selected facet value, e.g. level=error. */
export type FacetSelection = Record<string, string[]>

export type RecordsQuery = {
    /** Scan the whole buffer instead of the read budget (search). */
    fullScan?: boolean,
    /** Breser expression, empty for "everything". */
    query?: string
    /** Facet selections, applied by the backend against its facet index. */
    facets?: FacetSelection
    limit?: number
    /** Scan budget: how far back the backend looks for matches. */
    scan?: number
    /** Page backwards: the window ends before this sequence number. */
    beforeSeq?: number
    /** Page forwards: the window starts after this sequence number. */
    afterSeq?: number
    /** Centre the window on this sequence number (the context of one record). */
    aroundSeq?: number
    /** Records before/after aroundSeq (the server defaults to 5/5). */
    before?: number
    after?: number
    /** Newest first when true. */
    descending?: boolean
    /** How many bars the histogram is divided into. */
    buckets?: number
    /** Zoom window for the chart, in milliseconds (0 = open). */
    fromTs?: number
    toTs?: number
    /** Facet the chart's bars are split by. */
    group?: string

    /**
     * Timestamps bounding the read itself (ms). On a buffer whose timestamps are
     * sorted the server scans only this range instead of the whole window.
     */
    timeFrom?: number
    timeTo?: number
}

/**
 * Everything the UI needs to draw a table. Implemented by the HTTP client in
 * normal use and by an in-browser generator for demo mode, so the UI code never
 * branches on "is there a backend".
 */
export interface DataSource {
    fetchPage(query: RecordsQuery): Promise<RecordsPage>
    /** Counts per time bucket over the whole buffer, for the chart. */
    fetchHistogram(query: RecordsQuery): Promise<Histogram>
    /**
     * Facet counts over the whole buffer for a query.
     *
     * They belong to the question, not to the page: reading them from a page left
     * the sidebar numbers moving as the user scrolled.
     */
    fetchFacets(query: RecordsQuery): Promise<FacetsPage>
    fetchScanStatus(): Promise<Record<string, ScanStatus>>
    fetchBufferStats(): Promise<BufferStats>
    /** Sequence number to start following from. */
    latestSeq(): Promise<number>
}

export type FacetsPage = {
    facets: Record<string, FacetCount[]>
    /** How many matching records the counts cover. */
    facetRecords: number
    scanned: number
    elapsedMs: number
}

export const DEFAULT_LIMIT = 200
// The scan budget the UI asks for. It matches the backend's MAX_SCAN_LIMIT so
// facet counts and queries cover the whole buffer, not just its newest slice;
// over 100k records a full scan takes ~130ms unfiltered, ~330ms filtered.
export const DEFAULT_SCAN = 200_000
export const DEFAULT_HISTOGRAM_BUCKETS = 60

const toSelection = (facets?: FacetSelection): [string, string][] => {
    if (!facets) {
        return []
    }

    const pairs: [string, string][] = []
    for (const name of Object.keys(facets)) {
        for (const value of facets[name]) {
            pairs.push([name, value])
        }
    }

    return pairs
}

const FALLBACK_PAGE: RecordsPage = {
    items: [],
    facets: {},
    facetRecords: 0,
    firstSeq: 0,
    lastSeq: 0,
    hasMoreBefore: false,
    hasMoreAfter: false,
    scanned: 0,
    truncated: false,
}

/**
 * Reads windows from the Logdy process.
 *
 * `clientFetch` is injected instead of using fetch directly so the store can be
 * tested without a server, and so the demo build can swap in a generator.
 */
export class HttpDataSource implements DataSource {
    constructor(private readonly clientFetch: typeof fetch) {}

    async fetchPage(query: RecordsQuery): Promise<RecordsPage> {
        const params = new URLSearchParams()

        if (query.timeFrom) {
            params.set("from", String(query.timeFrom))
        }
        if (query.timeTo) {
            params.set("to", String(query.timeTo))
        }

        params.set("limit", String(query.limit ?? DEFAULT_LIMIT))
        if (query.fullScan) {
            params.set("scan", "all")
        } else {
        params.set("scan", String(query.scan ?? DEFAULT_SCAN))
        }
        // The page never carries facets any more: they describe the buffer, and a
        // read that counted them per page is what made the sidebar move while
        // scrolling. They come from fetchFacets.
        params.set("order", query.descending === false ? "asc" : "desc")
        params.set("columns", "1")

        if (query.query && query.query.trim().length > 0) {
            params.set("q", query.query)
        }

        // Facet selections are filtered by the process against its facet index,
        // not by the browser.
        for (const [name, value] of toSelection(query.facets)) {
            params.append("facet", `${name}:${value}`)
        }
        if (query.aroundSeq !== undefined && query.aroundSeq > 0) {
            params.set("around_seq", String(query.aroundSeq))
            if (query.before !== undefined) {
                params.set("before", String(query.before))
            }
            if (query.after !== undefined) {
                params.set("after", String(query.after))
            }
        } else if (query.beforeSeq !== undefined && query.beforeSeq > 0) {
            params.set("before_seq", String(query.beforeSeq))
        } else if (query.afterSeq !== undefined && query.afterSeq > 0) {
            params.set("after_seq", String(query.afterSeq))
        }

        const response = await this.clientFetch(`api/v1/records?${params.toString()}`)
        if (!response.ok) {
            const message = errorMessage(await response.text(), response.status)

            if (response.status === 400) {
                const kind = message.toLowerCase().includes("parsing errors") ? "parse" : "eval"
                throw new QueryError(message, kind)
            }

            throw new Error(message)
        }

        const body = await response.json()

        return toPage(body)
    }

    async fetchScanStatus(): Promise<Record<string, ScanStatus>> {
        const response = await this.clientFetch("api/v1/scan-status")
        if (!response.ok) {
            throw new Error(errorMessage(await response.text(), response.status))
        }
        return await response.json()
    }

    async fetchBufferStats(): Promise<BufferStats> {
        const response = await this.clientFetch("api/v1/meta")
        if (!response.ok) {
            throw new Error(errorMessage(await response.text(), response.status))
        }
        return await response.json()
    }

    async fetchFacets(query: RecordsQuery): Promise<FacetsPage> {
        const params = new URLSearchParams()

        params.set("scan", String(query.scan ?? DEFAULT_SCAN))

        if (query.timeFrom) {
            params.set("from", String(query.timeFrom))
        }
        if (query.timeTo) {
            params.set("to", String(query.timeTo))
        }

        if (query.query && query.query.trim().length > 0) {
            params.set("q", query.query)
        }

        for (const [name, value] of toSelection(query.facets)) {
            params.append("facet", `${name}:${value}`)
        }

        const response = await this.clientFetch(`api/v1/facets?${params.toString()}`)
        if (!response.ok) {
            throw new Error(errorMessage(await response.text(), response.status))
        }

        return toFacets(await response.json())
    }

    async fetchHistogram(query: RecordsQuery): Promise<Histogram> {
        const params = new URLSearchParams()

        params.set("buckets", String(query.buckets ?? DEFAULT_HISTOGRAM_BUCKETS))
        params.set("scan", String(query.scan ?? DEFAULT_SCAN))

        if (query.fromTs && query.fromTs > 0) {
            params.set("from", String(query.fromTs))
        }
        if (query.toTs && query.toTs > 0) {
            params.set("to", String(query.toTs))
        }

        if (query.group) {
            params.set("group", query.group)
        }

        if (query.query && query.query.trim().length > 0) {
            params.set("q", query.query)
        }

        for (const [name, value] of toSelection(query.facets)) {
            params.append("facet", `${name}:${value}`)
        }

        const response = await this.clientFetch(`api/v1/histogram?${params.toString()}`)
        if (!response.ok) {
            throw new QueryError(errorMessage(await response.text(), response.status), "parse")
        }

        const body = await response.json()

        return toHistogram(body)
    }

    async latestSeq(): Promise<number> {
        const response = await this.clientFetch("api/v1/meta")
        if (!response.ok) {
            return 0
        }

        const body = await response.json()
        return Number(body.last_seq ?? 0)
    }

    /** The pairs `facet=` parameters are built from. */
    static selectionPairs(facets?: FacetSelection): [string, string][] {
        return toSelection(facets)
    }
}

/**
 * A query the backend rejected.
 *
 * `parse` means the expression does not parse (nothing can be shown); `eval`
 * means it parses but failed while evaluating a record, where keeping the rows
 * already on screen is better than blanking the table.
 */
export class QueryError extends Error {
    constructor(message: string, readonly kind: "parse" | "eval") {
        super(message)
        this.name = "QueryError"
    }
}

/**
 * The API answers errors as {"error": "..."}; surfacing that string keeps the
 * search bar readable instead of dumping JSON at the user.
 */
export const errorMessage = (body: string, status: number): string => {
    try {
        const parsed = JSON.parse(body)
        if (parsed && typeof parsed.error === "string" && parsed.error.length > 0) {
            return parsed.error
        }
    } catch {
        // not JSON: fall through to the raw body
    }

    return body.trim().length > 0 ? body : `records request failed with ${status}`
}

/** Turns the API response into a page, tolerating an older backend's shape. */
export const toHistogram = (body: any): Histogram => ({
    firstTs: Number(body?.first_ts ?? 0),
    lastTs: Number(body?.last_ts ?? 0),
    bucketMs: Number(body?.bucket_ms ?? 0),
    counts: Array.isArray(body?.counts) ? body.counts.map((count: unknown) => Number(count)) : [],
    matched: Number(body?.matched ?? 0),
    scanned: Number(body?.scanned ?? 0),
    truncated: Boolean(body?.truncated),
    group: String(body?.group ?? ""),
    groups: Array.isArray(body?.groups)
        ? body.groups.map((group: any) => ({
            value: String(group?.value ?? ""),
            total: Number(group?.total ?? 0),
            counts: Array.isArray(group?.counts) ? group.counts.map((count: unknown) => Number(count)) : [],
        }))
        : [],
})

export const toFacets = (body: any): FacetsPage => {
    const facets: Record<string, FacetCount[]> = {}
    for (const name of Object.keys(body?.facets ?? {})) {
        facets[name] = (body.facets[name] ?? []).map((entry: any) => ({
            value: String(entry.value),
            count: Number(entry.count ?? 0),
        }))
    }

    return {
        facets,
        facetRecords: Number(body?.facet_records ?? 0),
        scanned: Number(body?.scanned ?? 0),
        elapsedMs: Number(body?.elapsed_ms ?? 0),
    }
}

export const toPage = (body: any): RecordsPage => {
    // Records come back without an id: the sequence number is their identity, and
    // the table and the paging de-duplication both key on it.
    const items: Message[] = (Array.isArray(body?.items) ? body.items : []).map((item: any) => ({
        ...item,
        id: item.id ?? String(item.seq ?? `${item.ts}-${item.mtype}`),
        // The read API calls the record's JSON payload "json"; the Message
        // shape (the WS one, the goja line object) calls it json_content.
        // Normalise once here so every browser-side reader — the drawer's
        // JSON field list, generated column handlers — sees the shape it
        // expects instead of undefined.
        json_content: item.json_content ?? item.json,
    }))

    const facets: Record<string, FacetCount[]> = {}
    for (const name of Object.keys(body?.facets ?? {})) {
        facets[name] = (body.facets[name] ?? []).map((entry: any) => ({
            value: String(entry.value),
            count: Number(entry.count ?? 0),
        }))
    }

    return {
        ...FALLBACK_PAGE,
        items,
        facets,
        facetRecords: Number(body?.facet_records ?? 0),
        firstSeq: Number(body?.first_seq ?? 0),
        lastSeq: Number(body?.last_seq ?? 0),
        dropped: Number(body?.dropped ?? 0),
        hasMoreBefore: Boolean(body?.has_more_before),
        hasMoreAfter: Boolean(body?.has_more_after),
        scanned: Number(body?.scanned ?? 0),
        elapsedMs: Number(body?.elapsed_ms ?? 0),
        truncated: Boolean(body?.truncated),
    }
}
