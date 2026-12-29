/** Small formatting helpers the copilot parts share. */

import MarkdownIt from "markdown-it";

export const escapeHtml = (text: string): string =>
    text.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");

/**
 * The inline markdown of a model reply: code spans and bold text, over
 * escaped HTML. The model never gets to inject markup: the text is escaped
 * first, only the two tags below are produced here.
 */
export const renderInlineMarkdown = (text: string): string => {
    let out = escapeHtml(text);
    out = out.replace(/`([^`\n]+)`/g, "<code>$1</code>");
    out = out.replace(/\*\*([^*\n]+)\*\*/g, "<strong>$1</strong>");
    return out;
};

/**
 * The block markdown of a model reply: paragraphs, lists, code blocks, tables
 * (GFM), links. Raw HTML is not rendered (markdown-it escapes it), so the
 * model cannot inject markup; links open in a new tab, and markdown-it refuses
 * script-bearing targets (javascript: and friends).
 */
const markdown = new MarkdownIt({ html: false, linkify: true, breaks: true });
const renderToken = markdown.renderer.rules.link_open;
markdown.renderer.rules.link_open = (tokens, idx, options, env, self) => {
    tokens[idx].attrSet("target", "_blank");
    tokens[idx].attrSet("rel", "noopener noreferrer");
    return renderToken ? renderToken(tokens, idx, options, env, self) : self.renderToken(tokens, idx, options);
};

export const renderMarkdown = (text: string): string => markdown.render(text);

/** "$0.0042" / "$1.23": a small USD amount, with enough digits to be visible. */
export const usageCost = (value: number): string => {
    const v = Number.isFinite(value) && value > 0 ? value : 0;
    return v >= 1 ? `$${v.toFixed(2)}` : `$${v.toFixed(4)}`;
};

/** "today 1.2M tok · $0.42 / $5.00": today's usage line; "" before the first call. */
export const usageLabel = (usage: {
    day: string;
    input: number;
    output: number;
    cached: number;
    calls: number;
    cost: number;
    budget: number;
}): string => {
    if (!usage || usage.calls <= 0) return "";
    let label = `today ${tokensLabel(usage.input + usage.output)} tok`;
    if (usage.cost > 0) label += ` · ${usageCost(usage.cost)}`;
    if (usage.budget > 0) label += ` / ${usageCost(usage.budget)}`;
    if (usage.budget > 0 && usage.cost >= usage.budget) label += " · budget spent";
    return label;
};

/** "8", "1.2k", "12k", "128k", "1.3M": a compact token count. */
export const tokensLabel = (tokens: number): string => {
    if (!Number.isFinite(tokens) || tokens <= 0) return "0";
    if (tokens < 1000) return String(Math.round(tokens));
    if (tokens < 1000000) {
        const thousands = tokens / 1000;
        return `${thousands >= 10 ? Math.round(thousands) : thousands.toFixed(1)}k`;
    }
    return `${(tokens / 1000000).toFixed(1)}M`;
};

/** A unix-millisecond timestamp as HH:mm:ss in the browser's zone. */
export const clockTime = (ms: number): string => {
    if (!ms) return "";
    const date = new Date(ms);
    const pad = (value: number) => String(value).padStart(2, "0");
    return `${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`;
};

/** "184 B", "96.4 KB", "12.1 MB": a compact byte label. */
export const bytesLabel = (bytes: number): string => {
    if (bytes < 1024) return `${bytes} B`;
    if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
};

/** The argument preview a tool chip shows: the JSON, clipped. */
export const argsPreview = (args: unknown, max = 140): string => {
    let text = "";
    try {
        text = JSON.stringify(args ?? {});
    } catch {
        text = String(args);
    }
    if (typeof text !== "string") text = String(text);
    return text.length > max ? text.slice(0, max - 1) + "…" : text;
};

/**
 * A tool's arguments or response as indented text for the expanded chip: the
 * response is the JSON string the server sent, so it is parsed and indented
 * when it parses, and shown as it came otherwise (plain text, an error).
 */
export const prettyValue = (value: unknown): string => {
    const asText = (input: unknown): string => {
        if (typeof input === "string") {
            try {
                return JSON.stringify(JSON.parse(input), null, 2);
            } catch {
                return input;
            }
        }
        try {
            return JSON.stringify(input, null, 2) ?? String(input);
        } catch {
            return String(input);
        }
    };
    return asText(value);
};
