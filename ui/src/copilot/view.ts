import { clockTime } from "./format";
import type { CopilotViewArgs } from "./types";

/**
 * The view fields a tool's arguments imply: the same names the read API and
 * ui_view use (q, from/to, order, facet selections). A widget row click or
 * "Open in table" replays them into the table.
 */
export const viewFromArgs = (args: Record<string, any> | undefined | null): CopilotViewArgs => {
    const view: CopilotViewArgs = {};
    if (!args) return view;
    if (typeof args.q === "string") view.q = args.q;
    if (typeof args.from === "number" && Number.isFinite(args.from)) view.from = args.from;
    if (typeof args.to === "number" && Number.isFinite(args.to)) view.to = args.to;
    if (args.order === "asc" || args.order === "desc") view.order = args.order;
    if (Array.isArray(args.facet)) view.facets = args.facet.map(String);
    return view;
};

/** Whether there is a view the table could adopt. */
export const hasView = (view: CopilotViewArgs): boolean =>
    typeof view.q === "string" ||
    typeof view.from === "number" ||
    typeof view.to === "number" ||
    view.order === "asc" ||
    view.order === "desc" ||
    (Array.isArray(view.facets) && view.facets.length > 0) ||
    typeof view.record === "number" ||
    view.reset === true;

/** The one-line description the view chip shows ("Window 13:45–14:00 · q: …"). */
export const describeView = (args: CopilotViewArgs): string => {
    const parts: string[] = [];
    if (args.reset) parts.push("reset filters");
    if (typeof args.q === "string") {
        parts.push(args.q.trim() ? `q: ${args.q.trim()}` : "query cleared");
    }
    if (typeof args.from === "number" || typeof args.to === "number") {
        const from = typeof args.from === "number" && args.from > 0 ? clockTime(args.from) : "…";
        const to = typeof args.to === "number" && args.to > 0 ? clockTime(args.to) : "now";
        parts.push(`window ${from}–${to}`);
    }
    if (Array.isArray(args.facets) && args.facets.length > 0) parts.push(`facets: ${args.facets.join(", ")}`);
    if (args.order === "asc" || args.order === "desc") parts.push(`order ${args.order}`);
    if (typeof args.record === "number") parts.push(`record #${args.record}`);
    return parts.length > 0 ? parts.join(" · ") : "view";
};
