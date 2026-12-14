import type { Message, Row } from "./types"

/**
 * Origins are browser-side: they narrow the window the user has loaded, the
 * query and facets narrow the buffer. Labels double as the filter-store keys,
 * so the sidebar toggles and the row matching speak the same language.
 */
export const ORIGIN_NA = "origin_na"

/** Reserved histogram group: split the chart's bars by the record's origin
 * instead of a facet. Mirrors the backend's http.Histogram ORIGIN_GROUP. */
export const ORIGIN_GROUP = "origins"

/** Display name for one series value of a grouped histogram. */
export function formatGroupValue(group: string | null, value: string): string {
    return group === ORIGIN_GROUP ? formatOriginLabel(value) : value
}

/** The file part of a path origin: its last segment. */
function fileBaseName(path: string): string {
    const cut = Math.max(path.lastIndexOf("/"), path.lastIndexOf("\\"))
    return cut >= 0 ? path.slice(cut + 1) : path
}

/** The one origin label a record counts under: a native log source first
 * (nginx, pm2, …) — with the file's name when the source reads a file — then
 * the legacy axes (container, file, port), then N/A. Mirrors the backend's
 * http.originLabel. */
export function originLabel(msg: Message): string {
    const o = msg.origin
    if (o?.source) {
        const file = o.file ? fileBaseName(o.file) : ""
        return "origin_source_" + o.source + (file ? "|" + file : "")
    }
    if (o?.container) {
        return "origin_container_" + o.container
    }
    if (o?.file) {
        return "origin_file_" + o.file
    }
    if (o?.port) {
        return "origin_port_" + o.port
    }
    return ORIGIN_NA
}

/** Origin counts over the loaded window; N/A first, then alphabetical. */
export function countOrigins(rows: Row[]): [string, number][] {
    const counts = new Map<string, number>()
    for (const row of rows) {
        const label = originLabel(row.msg)
        counts.set(label, (counts.get(label) ?? 0) + 1)
    }
    return [...counts.entries()].sort((a, b) => {
        if (a[0] === b[0]) {
            return 0
        }
        if (a[0] === ORIGIN_NA) {
            return -1
        }
        if (b[0] === ORIGIN_NA) {
            return 1
        }
        return a[0] > b[0] ? 1 : -1
    })
}

/**
 * Does one row survive the enabled origin toggles? Origin filters are OR-ed
 * among themselves; the query and the facets narrow the buffer before this
 * browser-side window filter runs.
 */
export function rowMatchesFilters(row: Row, enabled: string[]): boolean {
    if (enabled.length === 0) {
        return true
    }

    const origins = enabled.filter(f => f.startsWith("origin_"))
    if (origins.length > 0 && !origins.includes(originLabel(row.msg))) {
        return false
    }

    return true
}

/** Human label for a filter key. */
export function formatOriginLabel(label: string): string {
    const text = label
        .replace("origin_source_", "Source: ")
        .replace("origin_container_", "Container: ")
        .replace("origin_file_", "File: ")
        .replace("origin_port_", "Port: ")
        .replace(ORIGIN_NA, "N/A")

    // "Source: pm2|trader-out.log" → "Source: pm2 · trader-out.log"
    const bar = text.indexOf("|")
    return bar >= 0 ? text.slice(0, bar) + " · " + text.slice(bar + 1) : text
}
