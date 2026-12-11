import type { Message, Row } from "./types"

/**
 * Origins and row-state filters are browser-side: they narrow the window the
 * user has loaded, the query and facets narrow the buffer. Labels double as
 * the filter-store keys, so the sidebar toggles and the row matching speak the
 * same language.
 */
export const ORIGIN_NA = "origin_na"
export const STATE_FILTERS = ["read", "unread", "starred"] as const

/** Reserved histogram group: split the chart's bars by the record's origin
 * instead of a facet. Mirrors the backend's http.Histogram ORIGIN_GROUP. */
export const ORIGIN_GROUP = "origins"

/** Display name for one series value of a grouped histogram. */
export function formatGroupValue(group: string | null, value: string): string {
    return group === ORIGIN_GROUP ? formatOriginLabel(value) : value
}

/** The one origin label a record counts under: a native log source first
 * (nginx, pm2, …), then the legacy axes (container, file, port), then N/A. */
export function originLabel(msg: Message): string {
    const o = msg.origin
    if (o?.source) {
        return "origin_source_" + o.source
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

/** Read / unread / starred counts over the loaded window. */
export function countRowStates(rows: Row[]): Record<string, number> {
    let read = 0
    let starred = 0
    for (const row of rows) {
        if (row.opened) {
            read++
        }
        if (row.starred) {
            starred++
        }
    }
    return { read, unread: rows.length - read, starred }
}

/**
 * Does one row survive the enabled filter toggles? Row-state filters are
 * OR-ed among themselves (read or unread or starred), origin filters are
 * OR-ed among themselves, and the two groups are AND-ed.
 */
export function rowMatchesFilters(row: Row, enabled: string[]): boolean {
    if (enabled.length === 0) {
        return true
    }

    const states = enabled.filter(f => (STATE_FILTERS as readonly string[]).includes(f))
    const origins = enabled.filter(f => f.startsWith("origin_"))

    if (states.length > 0) {
        const matches =
            (states.includes("starred") && row.starred === true) ||
            (states.includes("read") && row.opened === true) ||
            (states.includes("unread") && row.opened !== true)
        if (!matches) {
            return false
        }
    }

    if (origins.length > 0 && !origins.includes(originLabel(row.msg))) {
        return false
    }

    return true
}

/** Human label for a filter key. */
export function formatOriginLabel(label: string): string {
    return label
        .replace("origin_source_", "Source: ")
        .replace("origin_container_", "Container: ")
        .replace("origin_file_", "File: ")
        .replace("origin_port_", "Port: ")
        .replace(ORIGIN_NA, "N/A")
}
