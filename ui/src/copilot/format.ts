/** Small formatting helpers the copilot parts share. */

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
