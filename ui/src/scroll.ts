import type { LoadShift } from "./store"

/**
 * The scroll position that keeps the rows under the viewport where they are
 * when a load adds or trims rows at an edge.
 *
 * The load's shift is in the store's internal order (newest first); the table
 * may present it reversed (`entriesOrder: "asc"` — the default, oldest on
 * top). Only rows that appear or disappear ABOVE the viewport move the content
 * under the reader; rows added at the display bottom leave the anchor alone.
 */
export const anchoredScrollTop = (
    scrollTop: number,
    shift: Pick<LoadShift, "added" | "addedAt" | "dropped" | "droppedAt">,
    order: "asc" | "desc" | undefined,
    rowHeight: number,
): number => {
    const desc = order === "desc"
    // "top" in the store's order is the display top only while newest is first
    const addedAtTop = desc ? shift.addedAt === "top" : shift.addedAt === "bottom"
    const droppedAtTop = shift.droppedAt === "top" ? desc : shift.droppedAt === "bottom"

    let next = scrollTop
    if (addedAtTop && shift.added > 0) {
        next += shift.added * rowHeight
    }
    if (droppedAtTop && shift.dropped > 0) {
        next -= shift.dropped * rowHeight
    }
    return Math.max(0, next)
}

/**
 * How far a replace load moved the content the reader was looking at, in rows:
 * positive means the same rows are now that many rows lower in the display,
 * negative means higher. null when the two pages share no row (a new query, a
 * jump) — there is nothing to keep anchored then.
 *
 * `before` and `after` are ids in the store's internal order (newest first);
 * `desc` is the layout's display order.
 */
export const displayShift = (before: string[], after: string[], desc: boolean): number | null => {
    if (before.length === 0 || after.length === 0) {
        return null
    }

    const beforeDisplay = desc ? before : [...before].reverse()
    const afterDisplay = desc ? after : [...after].reverse()
    const index = new Map<string, number>()
    afterDisplay.forEach((id, i) => index.set(id, i))

    for (let i = 0; i < beforeDisplay.length; i++) {
        const j = index.get(beforeDisplay[i])
        if (j !== undefined) {
            return j - i
        }
    }
    return null
}

/**
 * The time span a screenful of rows covers, as the chart should mark it: the
 * earliest and the latest timestamp among the visible rows. Rows without one
 * (a line the process could not stamp) are ignored; with none at all there is
 * nothing to mark.
 */
export const visibleTimeRange = (timestamps: number[]): { from: number, to: number } | null => {
    let from = Number.POSITIVE_INFINITY
    let to = Number.NEGATIVE_INFINITY

    for (const ts of timestamps) {
        if (!(ts > 0)) {
            continue
        }
        if (ts < from) from = ts
        if (ts > to) to = ts
    }

    return Number.isFinite(from) ? { from, to } : null
}
