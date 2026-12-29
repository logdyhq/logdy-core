/**
 * The copilot's own data model: a session is a list of messages, a message is
 * a list of parts in the order they happened. The same parts are the wire
 * transcript the server turns back into the provider's conversation, so the
 * browser — not the server — owns the state (a reload keeps the chat, and a
 * pending confirmation is just a tool call with no result).
 */

/** What the copilot may ask the UI to change: the fields of the ui_view tool. */
export type CopilotViewArgs = {
    q?: string;
    from?: number;
    to?: number;
    order?: "asc" | "desc";
    facets?: string[];
    record?: number;
    reset?: boolean;
};

/** The UI state a view action replaced, for Undo. */
export type CopilotViewSnapshot = {
    q: string;
    from: number; // unix milliseconds
    to: number; // unix milliseconds
    order: string;
    facets: Record<string, string[]>;
};

export type CopilotToolStatus = "running" | "ok" | "error" | "denied" | "blocked" | "waiting";

export type CopilotPart =
    | { t: "text"; text: string }
    /// The model's reasoning (reasoning_content), streamed before the answer.
    /// Progress for the user: never part of the transcript the model sees.
    | { t: "thinking"; text: string; done?: boolean }
    | {
          t: "tool";
          callId: string;
          name: string;
          args: Record<string, any>;
          status: CopilotToolStatus;
          summary?: string;
          result?: string;
          isError?: boolean;
      }
    | { t: "widget"; callId: string; kind: string; props: Record<string, any> }
    | { t: "view"; callId: string; props: CopilotViewArgs; undone?: boolean }
    | {
          t: "confirm";
          callId: string;
          name: string;
          args: Record<string, any>;
          title: string;
          detail: string;
          decision?: "approved" | "declined";
      }
    | { t: "error"; message: string }
    /// The older conversation folded into one summary (automatic compaction):
    /// the messages it replaced and when. It replays to the model as a user
    /// turn carrying the summary, so the next request is small again.
    | { t: "summary"; text: string; replaced: number; at: number }
    /// What the turn cost: the prompt, the answer, the cached share of the
    /// prompt (summed over the turn's completions), the context the latest
    /// call took out of the instance's window and the price when the instance
    /// configures one. UI-only, never replayed.
    | { t: "usage"; input: number; output: number; cached: number; context: number; window: number; cost?: number };

export type CopilotMessage = {
    id: string;
    role: "user" | "assistant";
    parts: CopilotPart[];
    createdAt: number;
};

export type CopilotSession = {
    id: string;
    title: string;
    messages: CopilotMessage[];
    createdAt: number;
    updatedAt: number;
    /** archived sessions are out of the active list (kept until deleted) */
    archived?: boolean;
};

/** The public half of a server-configured AI instance. */
export type CopilotInstance = { name: string; model: string; contextTokens?: number };

/** A record the user attached to a message (row menu / record drawer). */
export type CopilotRecordAttachment = {
    seq?: number;
    ts?: number;
    source?: string;
    text: string;
};

/** Today's usage ledger and the daily budget (GET api/ai/config). */
export type CopilotUsageInfo = {
    day: string;
    input: number;
    output: number;
    cached: number;
    calls: number;
    cost: number;
    budget: number;
};

/** The shared memory the agent keeps across conversations (server-side). */
export type CopilotMemory = {
    enabled: boolean;
    points: string[];
    text: string;
    updatedAt: number;
    maxPoints: number;
    maxBytes: number;
};

/** One frame of the chat stream (POST api/ai/chat). */
export type CopilotEvent =
    | { t: "text"; d?: string }
    | { t: "thinking"; d?: string }
    | {
          t: "tool";
          callId: string;
          name?: string;
          args?: Record<string, any>;
          status?: string;
          summary?: string;
          result?: string;
          isError?: boolean;
      }
    | { t: "widget"; callId: string; kind: string; props?: Record<string, any> }
    | { t: "view"; callId: string; props?: CopilotViewArgs }
    | { t: "confirm"; callId: string; name: string; args?: Record<string, any>; title?: string; detail?: string }
    | { t: "awaiting" }
    | { t: "usage"; input?: number; output?: number; cached?: number; context?: number; window?: number; cost?: number }
    | { t: "memory"; callId?: string; points?: string[] }
    | { t: "continue"; steps?: number; calls?: number }
    | { t: "done"; steps?: number }
    | { t: "error"; message?: string };

/** The transcript as the server reads it: the OpenAI-shaped conversation. */
export type CopilotWireToolCall = {
    id: string;
    name: string;
    args: Record<string, any>;
    result?: string;
    isError?: boolean;
};
export type CopilotWireMessage = {
    role: "user" | "assistant";
    text?: string;
    /** the assistant message's reasoning (its thinking parts) — the provider
     * gets it back as reasoning_content, which DeepSeek's thinking mode needs */
    reasoning?: string;
    toolCalls?: CopilotWireToolCall[];
};
export type CopilotWireContext = {
    q?: string;
    from?: number;
    to?: number;
    order?: string;
    rows?: number;
    /** the records the user attached to this message */
    records?: CopilotRecordAttachment[];
};
export type CopilotWireRequest = {
    instance: string;
    permission: "full" | "read";
    messages: CopilotWireMessage[];
    context: CopilotWireContext;
    approvals?: Record<string, boolean>;
};

/** The closed widget catalog: the UI registry has one component per kind. */
export const WIDGET_KINDS = ["records", "histogram", "signatures", "facets", "sources", "link"] as const;
export type WidgetKind = (typeof WIDGET_KINDS)[number];

/** The text of a message: its text parts, in order. */
export const messageText = (message: CopilotMessage): string =>
    message.parts
        .filter((part): part is Extract<CopilotPart, { t: "text" }> => part.t === "text")
        .map((part) => part.text)
        .join("");

/** The reasoning an assistant message carries: its thinking parts, in order. */
export const messageReasoning = (message: CopilotMessage): string =>
    message.parts
        .filter((part): part is Extract<CopilotPart, { t: "thinking" }> => part.t === "thinking")
        .map((part) => part.text)
        .join("\n");

/** The summary a compaction message carries ("" when it is not one). */
export const messageSummary = (message: CopilotMessage): string =>
    message.parts
        .filter((part): part is Extract<CopilotPart, { t: "summary" }> => part.t === "summary")
        .map((part) => part.text)
        .join("\n\n");

/** The lead-in the model sees before a compaction summary. */
export const SUMMARY_LEAD_IN = "The earlier conversation was compacted into this summary:\n\n";

/**
 * The transcript the turn endpoint takes: user messages by text, assistant
 * messages by their text and their tool calls (a call without a result is a
 * pending confirmation the next request answers with `approvals`).
 * Assistant messages that produced nothing yet are left out.
 */
export const toWireMessages = (messages: CopilotMessage[]): CopilotWireMessage[] => {
    const out: CopilotWireMessage[] = [];
    for (const message of messages) {
        if (message.role === "user") {
            const text = messageText(message);
            if (text) out.push({ role: "user", text });
            continue;
        }
        const summary = messageSummary(message);
        if (summary) {
            // the summary replays as a user turn: the model continues from it
            out.push({ role: "user", text: SUMMARY_LEAD_IN + summary });
            continue;
        }
        const text = messageText(message);
        const reasoning = messageReasoning(message);
        const toolCalls: CopilotWireToolCall[] = [];
        for (const part of message.parts) {
            if (part.t !== "tool") continue;
            const call: CopilotWireToolCall = { id: part.callId, name: part.name, args: part.args ?? {} };
            if (part.result !== undefined) {
                call.result = part.result;
                call.isError = Boolean(part.isError);
            }
            toolCalls.push(call);
        }
        if (!text && toolCalls.length === 0) continue;
        out.push({
            role: "assistant",
            text,
            ...(reasoning ? { reasoning } : {}),
            ...(toolCalls.length > 0 ? { toolCalls } : {}),
        });
    }
    return out;
};
