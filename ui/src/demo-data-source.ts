import { BreserFilterData, BreserSetQuery, buildFilterPayload, interpretFilterResult } from "./breser"
import { applyMiddlewares, buildRowContent } from "./rows"
import { generateData } from "./demo"
import type { DataSource, FacetCount, Histogram, RecordsPage, RecordsQuery } from "./data"
import type { Column, Middleware, Message } from "./types"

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

    /** Adds generated records, applying the layout middlewares like the process. */
    add(count: number, json: boolean) {
        const middlewares = this.middlewares()
        const now = Date.now()

        // A batch is backfilled over the recent past instead of all landing in the
        // same millisecond: the timeline chart is about traffic over time, and a
        // burst of 200 identical timestamps would make it a single spike.
        const spacing = count > 1 ? 320 : 0

        for (let i = 0; i < count; i++) {
            const data = generateData(json)
            const ts = now - (count - 1 - i) * spacing

            let message: Message = {
                id: `demo-${this.seq}-${ts}`,
                seq: this.seq++,
                log_type: 1,
                content: json ? JSON.stringify(data) : String(data),
                json_content: json ? data : undefined,
                is_json: json,
                ts,
            }

            if (middlewares.length > 0) {
                const applied = applyMiddlewares([message], middlewares, false)
                if (applied.length === 0) {
                    continue
                }
                message = applied[0]
            }

            this.messages.push(message)
        }

        if (this.messages.length > MAX_MESSAGES) {
            this.messages = this.messages.slice(this.messages.length - MAX_MESSAGES)
        }
    }

    async latestSeq(): Promise<number> {
        return this.seq
    }

    /** The records that match a query and facet selection. */
    private matching(query: RecordsQuery): Message[] {
        let candidates = this.messages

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
                    row.facets.some(facet => facet.name === name && values.includes(facet.value)),
                )
            })
        }

        return candidates
    }

    async fetchHistogram(query: RecordsQuery): Promise<Histogram> {
        if (!this.initialised) {
            const { BreserInit } = await import("./breser")
            await BreserInit()
            this.initialised = true
        }

        const buckets = query.buckets && query.buckets > 0 ? query.buckets : 60
        const all = this.messages
        const counts = new Array(buckets).fill(0)

        if (all.length === 0) {
            return { firstTs: 0, lastTs: 0, bucketMs: 0, counts, matched: 0, scanned: 0, truncated: false }
        }

        const first = Math.min(...all.map(message => message.ts))
        const last = Math.max(...all.map(message => message.ts))

        const bucketMs = last > first ? Math.max(1, Math.floor((last - first) / buckets)) : 1

        const matched = this.matching(query)
        for (const message of matched) {
            const index = last > first ? Math.min(buckets - 1, Math.max(0, Math.floor((message.ts - first) / bucketMs))) : 0
            counts[index]++
        }

        return {
            firstTs: first,
            lastTs: last,
            bucketMs,
            counts,
            matched: matched.length,
            scanned: all.length,
            truncated: false,
        }
    }

    async fetchPage(query: RecordsQuery): Promise<RecordsPage> {
        if (!this.initialised) {
            const { BreserInit } = await import("./breser")
            await BreserInit()
            this.initialised = true
        }

        let candidates = this.messages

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
        const counts = new Map<string, Map<string, number>>()
        candidates.forEach((_, index) => {
            for (const facet of rows[index].facets) {
                if (!counts.has(facet.name)) {
                    counts.set(facet.name, new Map())
                }
                const values = counts.get(facet.name)!
                values.set(facet.value, (values.get(facet.value) ?? 0) + 1)
            }
        })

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
            hasMoreAfter: false,
            scanned: candidates.length,
            truncated: page.length < items.length,
        }
    }
}
