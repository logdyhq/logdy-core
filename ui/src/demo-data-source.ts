import { BreserFilterData, BreserSetQuery, buildFilterPayload, interpretFilterResult } from "./breser"
import { applyMiddlewares, buildRowContent } from "./rows"
import { demoBufferRecordLimit } from "./demo-sources"
import { generateData } from "./demo"
import type { BufferStats, DataSource, FacetCount, FacetsPage, Histogram, RecordsPage, RecordsQuery, ScanStatus } from "./data"
import type { Column, Middleware, Message } from "./types"
import { ORIGIN_GROUP, originLabel } from "./origins"

/** The demo keeps an array, like a tiny process buffer, so paging works. */
const MAX_MESSAGES = 5000

/**
 * Demo mode has no Logdy process behind it, so it implements the same data
 * source the HTTP client does: the table, facets and paging code paths stay
 * identical, only the origin of the records differs.
 */
export class DemoDataSource implements DataSource {
    private messages: Message[] = []
    private seq = 0
    private initialised = false

    constructor(
        private readonly columns: () => Column[],
        private readonly correlationField: () => string | undefined,
        private readonly middlewares: () => Middleware[],
    ) {}

    /** Empties the demo buffer, like the process's reset: a load starts over. */
    reset() {
        this.messages = []
        this.seq = 0
    }

    /** Adds generated records at the current time, like a running process. */
    add(count: number, json: boolean) {
        const now = Date.now()

        for (let i = 0; i < count; i++) {
            this.push(generateData(json), json, now + i)
        }

        this.trim()
    }

    /**
     * Seeds the demo with two months of traffic and a few incidents.
     *
     * The timeline is the point of the demo: it needs a range wide enough to
     * select from and shape enough to be worth looking at. Peaks are days or
     * hours wide on purpose — a spike narrower than a bar is invisible.
     */
    seed(json: boolean) {
        const now = Date.now()
        const day = 24 * 60 * 60 * 1000
        const records: { ts: number, data: unknown }[] = []

        // baseline traffic: steady, a few lines an hour on average
        for (let i = 0; i < 900; i++) {
            records.push({ ts: now - day * 60 + Math.floor(Math.random() * day * 60), data: generateData(json) })
        }

        // incidents: a bad deploy, an outage, a retry storm, a busy morning
        const peaks = [
            { daysAgo: 53, hours: 6, count: 260 },
            { daysAgo: 38, hours: 3, count: 180 },
            { daysAgo: 22, hours: 10, count: 320 },
            { daysAgo: 7, hours: 2, count: 150 },
        ]

        for (const peak of peaks) {
            const start = now - day * peak.daysAgo

            for (let i = 0; i < peak.count; i++) {
                records.push({ ts: start + Math.floor(Math.random() * peak.hours * 3_600_000), data: generateData(json) })
            }
        }

        records.sort((a, b) => a.ts - b.ts)
        for (const record of records) {
            this.push(record.data, json, record.ts)
        }

        this.trim()
    }

    /** Facet value counts for a set of messages (the origins included, as
     *  the process counts them). */
    private facetCounts(messages: Message[]): Map<string, Map<string, number>> {
        const rows = messages.map(message => buildRowContent(this.columns(), message, this.correlationField()))
        const counts = new Map<string, Map<string, number>>()

        const bump = (name: string, value: string) => {
            if (!counts.has(name)) {
                counts.set(name, new Map())
            }
            const values = counts.get(name)!
            values.set(value, (values.get(value) ?? 0) + 1)
        }

        messages.forEach((message, i) => {
            for (const facet of rows[i].facets) {
                bump(facet.name, facet.value)
            }
            bump(ORIGIN_GROUP, originLabel(message))
        })

        return counts
    }

    /** Applies the layout middlewares and stores one record. */
    private push(data: unknown, json: boolean, ts: number) {
        let message: Message = {
            id: `demo-${this.seq}-${ts}`,
            seq: this.seq++,
            log_type: 1,
            content: json ? JSON.stringify(data) : String(data),
            json_content: json ? data : undefined,
            is_json: json,
            ts,
        }

        const middlewares = this.middlewares()
        if (middlewares.length > 0) {
            const applied = applyMiddlewares([message], middlewares, false)
            if (applied.length === 0) {
                return
            }
            message = applied[0]
        }

        this.messages.push(message)
    }

    private trim() {
        if (this.messages.length > MAX_MESSAGES) {
            this.messages = this.messages.slice(this.messages.length - MAX_MESSAGES)
        }
    }

    async latestSeq(): Promise<number> {
        return this.seq
    }

    /** The records that match a query and facet selection. */
    private matching(query: RecordsQuery): Message[] {
        let candidates = this.withinWindow(query)

        if (query.query && query.query.trim().length > 0) {
            const error = BreserSetQuery(query.query)
            if (error) {
                throw new Error(error)
            }

            const outcome = interpretFilterResult(BreserFilterData(buildFilterPayload(candidates)), candidates.length)
            if (outcome.error) {
                throw new Error(outcome.error)
            }

            if (outcome.indices) {
                const matches = new Set(outcome.indices)
                candidates = candidates.filter((_, index) => matches.has(index))
            }
        }

        if (query.facets && Object.keys(query.facets).length > 0) {
            const columns = this.columns()
            candidates = candidates.filter(message => {
                const row = buildRowContent(columns, message, this.correlationField())

                return Object.entries(query.facets!).every(([name, values]) =>
                    name === ORIGIN_GROUP
                        ? values.includes(originLabel(message))
                        : row.facets.some(facet => facet.name === name && values.includes(facet.value)),
                )
            })
        }

        return candidates
    }

    /** Facet counts over every message matching the query, independent of paging. */
    async fetchScanStatus(): Promise<Record<string, ScanStatus>> {
        // the demo's rows are local; there is never a scan in flight
        return {}
    }

    async fetchBufferStats(): Promise<BufferStats> {
        return {
            records: this.messages.length,
            bytes: 0,
            records_limit: demoBufferRecordLimit(),
            bytes_limit: 0,
            dropped_total: 0,
        }
    }

    /** The time window is a hard bound, like the server's from/to scan bounds. */
    private withinWindow(query: RecordsQuery): Message[] {
        return this.messages.filter(message =>
            (!query.timeFrom || message.ts >= query.timeFrom) &&
            (!query.timeTo || message.ts <= query.timeTo))
    }

    async fetchFacets(query: RecordsQuery): Promise<FacetsPage> {
        const startedAt = performance.now()

        if (!this.initialised) {
            const { BreserInit } = await import("./breser")
            await BreserInit()
            this.initialised = true
        }

        const candidates = this.matching(query)
        const counts = this.facetCounts(candidates)

        // A selected group keeps its sibling values: it counts over the rows
        // matching every OTHER selected name (mirrors the server's
        // self-excluding facet count), so several values of one group can be
        // picked while the other groups narrow as usual.
        const selection = query.facets ?? {}
        for (const name of Object.keys(selection)) {
            const others: Record<string, string[]> = {}
            for (const [other, values] of Object.entries(selection)) {
                if (other !== name) {
                    others[other] = values
                }
            }
            const wider = this.facetCounts(this.matching({ ...query, facets: others }))
            if (wider.has(name)) {
                counts.set(name, wider.get(name)!)
            }
        }

        const facets: Record<string, FacetCount[]> = {}
        for (const [name, values] of counts) {
            facets[name] = [...values.entries()]
                .map(([value, count]) => ({ value, count }))
                .sort((a, b) => (b.count - a.count) || a.value.localeCompare(b.value))
        }

        return {
            facets,
            facetRecords: candidates.length,
            scanned: this.messages.length,
            elapsedMs: Math.round((performance.now() - startedAt) * 100) / 100,
        }
    }

    async fetchHistogram(query: RecordsQuery): Promise<Histogram> {
        if (!this.initialised) {
            const { BreserInit } = await import("./breser")
            await BreserInit()
            this.initialised = true
        }

        const buckets = query.buckets && query.buckets > 0 ? query.buckets : 60

        // a zoom window narrows what the chart shows and what it counts
        const inWindow = (message: Message) =>
            (!query.fromTs || message.ts >= query.fromTs) && (!query.toTs || message.ts <= query.toTs)

        const all = this.messages.filter(inWindow)
        const counts = new Array(buckets).fill(0)

        const group = query.group ?? ""

        if (all.length === 0) {
            return { firstTs: 0, lastTs: 0, bucketMs: 0, counts, matched: 0, scanned: 0, truncated: false, group, groups: [] }
        }

        const first = Math.min(...all.map(message => message.ts))
        const last = Math.max(...all.map(message => message.ts))

        const bucketMs = last > first ? Math.max(1, Math.floor((last - first) / buckets)) : 1

        const matched = this.matching(query).filter(inWindow)
        const series = new Map<string, { total: number, counts: number[] }>()

        for (const message of matched) {
            const index = last > first ? Math.min(buckets - 1, Math.max(0, Math.floor((message.ts - first) / bucketMs))) : 0
            counts[index]++

            if (group === "") {
                continue
            }

            // the same facet values the sidebar counts, so the two agree
            const values = buildRowContent(this.columns(), message, this.correlationField())
                .facets.filter(facet => facet.name === group)
            const names = values.length > 0 ? values.map(facet => facet.value) : ["(none)"]

            for (const name of names) {
                if (!series.has(name)) {
                    series.set(name, { total: 0, counts: new Array(buckets).fill(0) })
                }

                const entry = series.get(name)!
                entry.total++
                entry.counts[index]++
            }
        }

        const groups = [...series.entries()]
            .map(([value, entry]) => ({ value, total: entry.total, counts: entry.counts }))
            .sort((a, b) => (b.total - a.total) || a.value.localeCompare(b.value))

        return {
            firstTs: first,
            lastTs: last,
            bucketMs,
            counts,
            matched: matched.length,
            scanned: all.length,
            truncated: false,
            group,
            groups,
        }
    }

    async fetchPage(query: RecordsQuery): Promise<RecordsPage> {
        const startedAt = performance.now()

        if (!this.initialised) {
            const { BreserInit } = await import("./breser")
            await BreserInit()
            this.initialised = true
        }

        let candidates = this.withinWindow(query)

        if (query.query && query.query.trim().length > 0) {
            const error = BreserSetQuery(query.query)
            if (error) {
                throw new Error(error)
            }

            const outcome = interpretFilterResult(BreserFilterData(buildFilterPayload(candidates)), candidates.length)
            if (outcome.error) {
                throw new Error(outcome.error)
            }

            if (outcome.indices) {
                const matches = new Set(outcome.indices)
                candidates = candidates.filter((_, index) => matches.has(index))
            }
        }

        const rows = candidates.map(message =>
            buildRowContent(this.columns(), message, this.correlationField()),
        )

        // faceted rows are what the sidebar counts
        const counts = this.facetCounts(candidates)

        if (query.facets && Object.keys(query.facets).length > 0) {
            const kept: number[] = []
            candidates.forEach((_, index) => {
                const facets = rows[index].facets
                const matches = Object.entries(query.facets!).every(([name, values]) =>
                    facets.some(facet => facet.name === name && values.includes(facet.value)),
                )
                if (matches) {
                    kept.push(index)
                }
            })
            candidates = kept.map(index => candidates[index])
        }

        // newest first, then the requested window
        let items = [...candidates].reverse()

        if (query.beforeSeq !== undefined && query.beforeSeq > 0) {
            items = items.filter(message => (message.seq ?? 0) < query.beforeSeq!)
        }

        if (query.afterSeq !== undefined && query.afterSeq > 0) {
            // forward paging keeps the oldest records after the cursor
            items = items.filter(message => (message.seq ?? 0) > query.afterSeq!)
            items = items.reverse()
        }

        const scan = query.scan && query.scan > 0 ? query.scan : items.length
        items = items.slice(0, scan)

        const limit = query.limit && query.limit > 0 ? query.limit : items.length
        const page = items.slice(0, limit)

        const facets: Record<string, FacetCount[]> = {}
        for (const [name, values] of counts) {
            facets[name] = [...values.entries()]
                .map(([value, count]) => ({ value, count }))
                .sort((a, b) => (b.count - a.count) || a.value.localeCompare(b.value))
        }

        const firstSeq = this.messages.length > 0 ? (this.messages[0].seq ?? 0) : 0
        const lastSeq = this.messages.length > 0 ? (this.messages[this.messages.length - 1].seq ?? 0) : 0

        return {
            items: page,
            facets,
            facetRecords: candidates.length,
            firstSeq,
            lastSeq,
            hasMoreBefore: page.length > 0 && (page[page.length - 1].seq ?? 0) > firstSeq,
            hasMoreAfter: page.length > 0 && (page[0].seq ?? 0) < lastSeq,
            scanned: candidates.length,
            elapsedMs: Math.round((performance.now() - startedAt) * 100) / 100,
            truncated: page.length < items.length,
        }
    }
}
