// Deterministic data for the e2e suite: 120 JSON records with a known mix of
// levels, methods and durations, so a query's expected row count is exact.
export const RECORDS = 100

export type FixtureRecord = Record<string, unknown>

export const buildRecords = (): FixtureRecord[] =>
    Array.from({ length: RECORDS }, (_, index) => ({
        level: index % 3 === 0 ? "error" : "info",
        method: index % 2 === 0 ? "GET" : "POST",
        duration: (index * 7) % 250,
        n: index,
    }))

export const toJSONL = (records: FixtureRecord[]): string =>
    records.map(record => JSON.stringify(record)).join("\n") + "\n"

// Queries and the exact number of records they must match.
export const QUERY_COUNTS: { query: string; count: number; label: string }[] = [
    { query: 'level == "error"', count: 34, label: "bare field path" },
    { query: 'data.level == "error"', count: 34, label: "data root" },
    { query: 'method == "GET"', count: 50, label: "bare method" },
    { query: 'level == "error" and method == "GET"', count: 17, label: "and" },
    { query: 'level == "error" or method == "GET"', count: 67, label: "or" },
    { query: 'duration > 150', count: 35, label: "number comparison" },
    { query: 'duration <= 150', count: 65, label: "comparison, other side" },
    { query: '@contains(raw, "error")', count: 34, label: "function over raw" },
    { query: 'level == "error" and duration > 100', count: 19, label: "and with numbers" },
]
