// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vitest";
import { createPinia, setActivePinia } from "pinia";

import { useMainStore } from "../store";
import {
    RAIL_WIDTH_DEFAULT,
    RAIL_WIDTH_MAX,
    RAIL_WIDTH_MIN,
    COMPACT_AT,
    archiveSession,
    clearMemory,
    deleteSession,
    clampCopilotRailWidth,
    saveMemoryText,
    compactSession,
    shouldCompact,
    copilotState,
    newSession,
    renameSession,
    sessionList,
    unarchiveSession,
    setFull,
    setOpen,
    currentSession,
    initCopilot,
    refreshInstances,
    resumeToolCall,
    sendMessage,
    setInstance,
    setPermission,
    setRailWidth,
    attachRecord,
    removeAttachment,
    undoView,
} from "./state";
import { SUMMARY_LEAD_IN, messageText, toWireMessages, type CopilotMessage } from "./types";
import { describeView, hasView, viewFromArgs } from "./view";
import { prettyValue, renderInlineMarkdown, renderMarkdown, tokensLabel, usageCost, usageLabel } from "./format";

const encoder = new TextEncoder();

const sseBody = (frames: any[]): ReadableStream<Uint8Array> =>
    new ReadableStream({
        start(controller) {
            for (const frame of frames) controller.enqueue(encoder.encode("data: " + JSON.stringify(frame) + "\n\n"));
            controller.close();
        },
    });

const waitFor = async (condition: () => boolean, attempts = 100): Promise<void> => {
    for (let i = 0; i < attempts; i++) {
        if (condition()) return;
        await new Promise((resolve) => setTimeout(resolve, 5));
    }
    throw new Error("condition was not met in time");
};

type StubOptions = {
    sessions?: any[];
    sessionsEnabled?: boolean;
    memory?: { enabled?: boolean; points?: string[] };
    usage?: any;
};

const memoryFromContent = (body: any, previous: string[] = []) => {
    const parse = (text: string) =>
        String(text || "")
            .split("\n")
            .map((line) => line.trim())
            .map((line) => line.replace(/^[-*•]\s*/, "").trim())
            .filter(Boolean);
    const points = body?.mode === "append" ? [...previous, ...parse(body?.content)] : parse(body?.content);
    return {
        enabled: true,
        points,
        text: points.map((point: string) => `- ${point}`).join("\n"),
        updatedAt: 1,
        maxPoints: 20,
        maxBytes: 16384,
    };
};

const stubFetch = (
    framesByCall: any[][],
    options: StubOptions = {}
): { fetchMock: any; calls: { url: string; method: string; body?: any }[] } => {
    const calls: { url: string; method: string; body?: any }[] = [];
    let memory = memoryFromContent({ mode: "replace", content: (options.memory?.points ?? []).map((p) => `- ${p}`).join("\n") });
    memory.enabled = options.memory?.enabled ?? true;
    const fetchMock = vi.fn(async (input: any, init?: any) => {
        const url = String(input);
        const method = String(init?.method || "GET").toUpperCase();
        calls.push({ url, method, body: init?.body ? JSON.parse(init.body) : undefined });
        if (url.includes("api/ai/config")) {
            return {
                ok: true,
                status: 200,
                json: async () => ({
                    instances: [{ name: "Fake", model: "fake-model" }],
                    ...(options.usage ? { usage: options.usage } : {}),
                }),
            } as any;
        }
        if (url.includes("api/ai/sessions")) {
            if (method === "GET") {
                return {
                    ok: true,
                    status: 200,
                    json: async () => ({ enabled: options.sessionsEnabled ?? true, sessions: options.sessions ?? [] }),
                } as any;
            }
            return { ok: true, status: 200, json: async () => ({ ok: true }) } as any;
        }
        if (url.includes("api/ai/memory")) {
            if (method === "GET") {
                return { ok: true, status: 200, json: async () => memory } as any;
            }
            memory = memoryFromContent(init?.body ? JSON.parse(init.body) : {}, memory.points);
            return { ok: true, status: 200, json: async () => memory } as any;
        }
        if (url.includes("api/ai/compact")) {
            return {
                ok: true,
                status: 200,
                json: async () => ({ summary: "Earlier: the user asked about errors; records found 3." }),
            } as any;
        }
        const frames = framesByCall.length > 0 ? framesByCall.shift()! : [{ t: "done" }];
        return { ok: true, status: 200, body: sseBody(frames) } as any;
    });
    (globalThis as any).fetch = fetchMock;
    return { fetchMock, calls };
};

const freshState = () => {
    copilotState.loaded = true;
    copilotState.open = true;
    copilotState.full = false;
    copilotState.railWidth = RAIL_WIDTH_DEFAULT;
    copilotState.sessions = [];
    copilotState.currentId = "";
    copilotState.instances = [{ name: "Fake", model: "fake-model" }];
    copilotState.instance = "Fake";
    copilotState.permission = "full";
    copilotState.running = false;
    copilotState.notice = "";
    copilotState.configError = "";
    copilotState.urlNotice = "";
    copilotState.waiting = false;
    copilotState.compacting = false;
    copilotState.sessionsLoaded = false;
    copilotState.sessionsEnabled = true;
    copilotState.memory = { enabled: false, points: [], text: "", updatedAt: 0, maxPoints: 20, maxBytes: 16384 };
    copilotState.attachments = [];
    copilotState.usage = { day: "", input: 0, output: 0, cached: 0, calls: 0, cost: 0, budget: 0 };
    localStorage.clear();
    // the address bar is part of the browser state the tests reset
    window.history.replaceState(null, "", "/");
};

describe("copilot transcript helpers", () => {
    it("turns messages into the wire transcript", () => {
        const messages: CopilotMessage[] = [
            { id: "u", role: "user", parts: [{ t: "text", text: "what is failing?" }], createdAt: 1 },
            {
                id: "a",
                role: "assistant",
                createdAt: 2,
                parts: [
                    { t: "text", text: "Mostly " },
                    { t: "tool", callId: "c1", name: "records", args: { limit: 3 }, status: "ok", result: `{"items":[]}` },
                    { t: "widget", callId: "c1", kind: "records", props: { limit: 3 } },
                    { t: "view", callId: "c2", props: { q: "level == 1" } },
                    { t: "tool", callId: "c3", name: "buffer_reset", args: {}, status: "waiting" },
                    { t: "confirm", callId: "c3", name: "buffer_reset", args: {}, title: "?", detail: "" },
                ],
            },
            { id: "empty", role: "assistant", parts: [], createdAt: 3 },
        ];

        const wire = toWireMessages(messages);
        expect(wire).toHaveLength(2);
        expect(wire[0]).toEqual({ role: "user", text: "what is failing?" });
        expect(wire[1].role).toBe("assistant");
        expect(wire[1].text).toBe("Mostly ");
        expect(wire[1].toolCalls).toEqual([
            { id: "c1", name: "records", args: { limit: 3 }, result: `{"items":[]}`, isError: false },
            { id: "c3", name: "buffer_reset", args: {} },
        ]);
        expect(wire[1].toolCalls![1]).not.toHaveProperty("result", "a pending call has no result");
        expect(messageText(messages[1])).toBe("Mostly ");
    });

    it("replays an assistant message's reasoning as the wire reasoning", () => {
        const messages: CopilotMessage[] = [
            {
                id: "a",
                role: "assistant",
                createdAt: 1,
                parts: [
                    { t: "thinking", text: "first I look", done: true },
                    { t: "tool", callId: "c1", name: "meta", args: {}, status: "ok", result: "{}" },
                    { t: "thinking", text: "then I answer", done: true },
                    { t: "text", text: "Done." },
                ],
            },
        ];
        const wire = toWireMessages(messages);
        expect(wire[0].reasoning).toBe("first I look\nthen I answer");
        expect(wire[0].text).toBe("Done.");
        expect(wire[0].toolCalls).toHaveLength(1);

        const plain = toWireMessages([
            { id: "b", role: "assistant", createdAt: 1, parts: [{ t: "text", text: "hi" }] },
        ]);
        expect(plain[0]).not.toHaveProperty("reasoning");
    });

    it("reads the view out of a tool's arguments", () => {
        expect(viewFromArgs({ q: "level == 1", limit: 3 })).toEqual({ q: "level == 1" });
        expect(viewFromArgs({ q: "x", from: 10, to: 20, order: "asc", facet: ["Level:error"] })).toEqual({
            q: "x",
            from: 10,
            to: 20,
            order: "asc",
            facets: ["Level:error"],
        });
        expect(hasView(viewFromArgs({ limit: 3 }))).toBe(false);
        expect(hasView(viewFromArgs({ q: "" }))).toBe(true);
        expect(hasView({ reset: true })).toBe(true);
    });

    it("describes a view change for the chip", () => {
        expect(describeView({ q: "level == 1", order: "desc" })).toBe(`q: level == 1 · order desc`);
        expect(describeView({ q: "", reset: true })).toBe("reset filters · query cleared");
        expect(describeView({ record: 12 })).toBe("record #12");
        expect(describeView({})).toBe("view");
    });

    it("pretty-prints a tool's arguments and response", () => {
        expect(prettyValue(`{"items":[{"id":"/root/.pm2/logs/trader-out.log"}],"attached":true}`)).toBe(
            `{\n  "items": [\n    {\n      "id": "/root/.pm2/logs/trader-out.log"\n    }\n  ],\n  "attached": true\n}`
        );
        expect(prettyValue({ limit: 3 })).toBe(`{\n  "limit": 3\n}`);
        expect(prettyValue("not json — a plain error")).toBe("not json — a plain error");
        expect(prettyValue('"quoted"')).toBe('"quoted"');
    });

    it("escapes HTML in model text before applying inline markdown", () => {
        const html = renderInlineMarkdown("<script>alert(1)</script> and `code` and **bold**");
        expect(html).not.toContain("<script>");
        expect(html).toContain("&lt;script&gt;");
        expect(html).toContain("<code>code</code>");
        expect(html).toContain("<strong>bold</strong>");
    });

    it("renders markdown blocks, tables and code without letting the model inject markup", () => {
        const html = renderMarkdown(
            [
                "First **point** and `code`.",
                "",
                "| name | count |",
                "| --- | --- |",
                "| error | 3 |",
                "",
                "```json",
                '{"a": 1}',
                "```",
                "",
                "<script>alert(1)</script>",
                "",
                "[bad](javascript:alert(1)) [ok](https://example.com)",
            ].join("\n")
        );
        expect(html).toContain("<table>");
        expect(html).toContain("<th>name</th>");
        expect(html).toContain("<td>error</td>");
        expect(html).toContain("<strong>point</strong>");
        expect(html).toContain("<code>code</code>");
        expect(html).toContain('<pre><code class="language-json">');
        expect(html).not.toContain("<script>");
        expect(html).toContain("&lt;script&gt;");
        expect(html).not.toContain('href="javascript');
        expect(html).toContain('target="_blank"');
        expect(html).toContain("https://example.com");
    });

    it("replays a compaction summary as a user turn", () => {
        const messages: CopilotMessage[] = [
            { id: "m0", role: "assistant", parts: [{ t: "summary", text: "We found 3 errors.", replaced: 6, at: 1 }], createdAt: 1 },
            { id: "m1", role: "user", parts: [{ t: "text", text: "and then?" }], createdAt: 2 },
        ];
        expect(toWireMessages(messages)).toEqual([
            { role: "user", text: SUMMARY_LEAD_IN + "We found 3 errors." },
            { role: "user", text: "and then?" },
        ]);
    });

    it("labels token counts compactly", () => {
        expect(tokensLabel(0)).toBe("0");
        expect(tokensLabel(842)).toBe("842");
        expect(tokensLabel(1234)).toBe("1.2k");
        expect(tokensLabel(45300)).toBe("45k");
        expect(tokensLabel(128000)).toBe("128k");
        expect(tokensLabel(1300000)).toBe("1.3M");
    });

    it("labels today's usage and the budget", () => {
        expect(usageCost(0)).toBe("$0.0000");
        expect(usageCost(0.0042)).toBe("$0.0042");
        expect(usageCost(2.5)).toBe("$2.50");
        const base = { day: "2026-12-29", input: 1_200_000, output: 30_000, cached: 0, calls: 3, cost: 0.42, budget: 0 };
        expect(usageLabel({ ...base, calls: 0 })).toBe("");
        expect(usageLabel(base)).toBe("today 1.2M tok · $0.4200");
        expect(usageLabel({ ...base, cost: 1.5, budget: 5 })).toBe("today 1.2M tok · $1.50 / $5.00");
        expect(usageLabel({ ...base, cost: 5, budget: 5 })).toContain("budget spent");
        expect(usageLabel({ ...base, cost: 0, budget: 0 })).toBe("today 1.2M tok");
    });
});

describe("copilot sessions", () => {
    beforeEach(() => {
        setActivePinia(createPinia());
        freshState();
    });

    it("renames, archives and restores sessions", () => {
        copilotState.sessions = [
            { id: "a", title: "first", messages: [], createdAt: 1, updatedAt: 3 },
            { id: "b", title: "second", messages: [], createdAt: 2, updatedAt: 2 },
        ];
        copilotState.currentId = "a";

        renameSession("a", "  renamed   chat  ");
        expect(copilotState.sessions[0].title).toBe("renamed chat");

        archiveSession("a");
        expect(copilotState.sessions[0].archived).toBe(true);
        expect(copilotState.currentId).toBe("b");
        expect(sessionList().map((item) => item.id)).toEqual(["b"]);

        unarchiveSession("a");
        expect(copilotState.sessions[0].archived).toBe(false);
        expect(sessionList().map((item) => item.id)).toEqual(["a", "b"]);

        // archiving every session leaves a fresh one current and active
        archiveSession("a");
        archiveSession("b");
        const active = copilotState.sessions.filter((item) => !item.archived);
        expect(active).toHaveLength(1);
        expect(copilotState.currentId).toBe(active[0].id);
    });

    it("keeps archived sessions out of the wire thread list but still in the store", () => {
        copilotState.sessions = [
            { id: "a", title: "first", messages: [], createdAt: 1, updatedAt: 3, archived: true },
            { id: "b", title: "second", messages: [], createdAt: 2, updatedAt: 2 },
        ];
        expect(sessionList().map((item) => item.id)).toEqual(["b"]);
        expect(copilotState.sessions).toHaveLength(2);
    });
});

describe("copilot state", () => {
    beforeEach(() => {
        setActivePinia(createPinia());
        freshState();
        vi.restoreAllMocks();
    });

    it("loads the server's instances and keeps the selection", async () => {
        stubFetch([[]]);
        await refreshInstances();
        expect(copilotState.instances).toEqual([{ name: "Fake", model: "fake-model" }]);
        expect(copilotState.instance).toBe("Fake");
        expect(copilotState.configError).toBe("");

        setInstance("Other");
        expect(copilotState.instance).toBe("Other");

        // a selection that no longer exists falls back to the first instance
        stubFetch([[]]);
        copilotState.instance = "Gone";
        await refreshInstances();
        expect(copilotState.instance).toBe("Fake");
    });

    it("explains an empty instance list", async () => {
        (globalThis as any).fetch = vi.fn(async () => ({ ok: true, status: 200, json: async () => ({ instances: [] }) }));
        await refreshInstances();
        expect(copilotState.instances).toEqual([]);
        expect(copilotState.configError).toContain("--ai-instances");
    });

    it("initCopilot creates a session and reads the saved preference", () => {
        copilotState.loaded = false;
        localStorage.setItem("logdy.copilot.prefs", JSON.stringify({ open: true, permission: "read", instance: "Fake" }));
        (globalThis as any).fetch = vi.fn(async () => ({ ok: true, status: 200, json: async () => ({ instances: [] }) }));
        initCopilot();
        expect(copilotState.sessions.length).toBe(1);
        expect(copilotState.currentId).toBe(copilotState.sessions[0].id);
        expect(copilotState.permission).toBe("read");
        expect(copilotState.open).toBe(true);
    });

    it("runs a turn: text, tool, widget, view, confirm and resume", async () => {
        const frames = [
            { t: "text", d: "Most failures are " },
            { t: "text", d: "`disk full`." },
            { t: "tool", callId: "c1", name: "records", args: { limit: 3 }, status: "running" },
            { t: "tool", callId: "c1", status: "ok", summary: "3 rows", result: `{"items":[]}` },
            { t: "widget", callId: "c1", kind: "records", props: { limit: 3 } },
            { t: "tool", callId: "c2", name: "ui_view", args: { q: 'level == "error"' }, status: "running" },
            { t: "tool", callId: "c2", status: "ok", summary: "view" },
            { t: "view", callId: "c2", props: { q: 'level == "error"' } },
            { t: "tool", callId: "c3", name: "buffer_reset", args: {}, status: "running" },
            { t: "confirm", callId: "c3", name: "buffer_reset", title: "Reset the buffer?", detail: "Everything goes." },
            { t: "awaiting" },
        ];
        const resumed = [
            { t: "tool", callId: "c3", status: "ok", summary: "reset", result: `{"reset":true}` },
            { t: "text", d: "Done." },
            { t: "done", steps: 1 },
        ];
        const { calls } = stubFetch([frames, resumed]);

        sendMessage("what is failing?");
        expect(copilotState.running).toBe(true);
        await waitFor(() => !copilotState.running);

        const session = currentSession();
        expect(session.title).toBe("what is failing?");
        expect(session.messages).toHaveLength(2);
        const assistant = session.messages[1];
        const parts = assistant.parts;
        expect(parts.filter((p) => p.t === "text")).toEqual([{ t: "text", text: "Most failures are `disk full`." }]);
        const records = parts.find((p) => p.t === "tool" && p.callId === "c1");
        expect(records).toMatchObject({ status: "ok", summary: "3 rows", result: `{"items":[]}` });
        expect(parts.find((p) => p.t === "widget")).toMatchObject({ kind: "records", props: { limit: 3 } });
        expect(parts.find((p) => p.t === "view")).toMatchObject({ props: { q: 'level == "error"' } });
        expect(parts.find((p) => p.t === "confirm")).toMatchObject({
            callId: "c3",
            title: "Reset the buffer?",
            detail: "Everything goes.",
        });
        expect(parts.find((p) => p.t === "tool" && p.callId === "c3")).toMatchObject({ status: "waiting" });

        // the view event went to the table's store
        const store = useMainStore();
        expect(store.searchbar).toBe('level == "error"');

        // the transcript the first request carried: the user's message only
        const first = calls.find((c) => c.url.includes("api/ai/chat"))!;
        expect(first.body.messages).toEqual([{ role: "user", text: "what is failing?" }]);
        expect(first.body.instance).toBe("Fake");
        expect(first.body.permission).toBe("full");
        expect(first.body.context).toMatchObject({ q: "", rows: 0 });

        // answer the confirmation: the next request carries the approval and
        // the pending call has no result yet
        resumeToolCall("c3", true);
        expect(copilotState.running).toBe(true);
        await waitFor(() => !copilotState.running);

        const chatCalls = calls.filter((c) => c.url.includes("api/ai/chat"));
        expect(chatCalls).toHaveLength(2);
        const second = chatCalls[1].body;
        expect(second.approvals).toEqual({ c3: true });
        const assistantWire = second.messages[1];
        expect(assistantWire.toolCalls.find((c: any) => c.id === "c3")).not.toHaveProperty("result");
        expect(assistantWire.toolCalls.find((c: any) => c.id === "c1").result).toBe(`{"items":[]}`);
        expect(second.messages[0]).toEqual({ role: "user", text: "what is failing?" });

        // the resumed turn updated the pending tool and added the final text
        const after = currentSession().messages[1];
        expect(after.parts.find((p) => p.t === "tool" && p.callId === "c3")).toMatchObject({ status: "ok" });
        expect(after.parts[after.parts.length - 1]).toEqual({ t: "text", text: "Done." });
        expect(after.parts.find((p) => p.t === "confirm")).toMatchObject({ decision: "approved" });
    });

    it("carries a long turn on across segments", async () => {
        const first = [
            { t: "text", d: "Working. " },
            { t: "tool", callId: "c1", name: "records", args: { limit: 1 }, status: "running" },
            { t: "tool", callId: "c1", status: "ok", summary: "1 rows", result: "{}" },
            { t: "continue", steps: 16, calls: 1 },
        ];
        const second = [
            { t: "text", d: "Done." },
            { t: "done", steps: 1 },
        ];
        const { calls } = stubFetch([first, second]);

        sendMessage("investigate");
        expect(copilotState.running).toBe(true);
        await waitFor(() => !copilotState.running);

        const chat = calls.filter((c) => c.url.includes("api/ai/chat"));
        expect(chat).toHaveLength(2);
        // the second segment re-sends the transcript, with the tool result
        expect(chat[1].body.messages).toHaveLength(2);
        expect(chat[1].body.messages[1].toolCalls.find((c: any) => c.id === "c1").result).toBe("{}");
        expect(chat[1].body).not.toHaveProperty("approvals");

        // one assistant message carried the whole turn, no error, no stop
        const session = currentSession();
        expect(session.messages).toHaveLength(2);
        const parts = session.messages[1].parts;
        expect(parts.filter((p) => p.t === "text").map((p: any) => p.text)).toEqual(["Working. ", "Done."]);
        expect(parts.find((p) => p.t === "tool")).toMatchObject({ status: "ok" });
        expect(parts.some((p) => p.t === "error")).toBe(false);
        expect(copilotState.progress).toBe("");
    });

    it("streams the model's reasoning as a thinking part and replays it as the wire reasoning", async () => {
        stubFetch([
            [
                { t: "thinking", d: "Let me " },
                { t: "thinking", d: "look at the buffer. " },
                { t: "text", d: "All good." },
                { t: "done" },
            ],
        ]);

        sendMessage("anything wrong?");
        await waitFor(() => !copilotState.running);
        const parts = currentSession().messages[1].parts;
        expect(parts.filter((p) => p.t === "thinking")).toEqual([
            { t: "thinking", text: "Let me look at the buffer. ", done: true },
        ]);
        // the wire transcript carries the answer and the reasoning it came
        // with — DeepSeek's thinking mode rejects a history without it
        expect(toWireMessages(currentSession().messages)).toEqual([
            { role: "user", text: "anything wrong?" },
            { role: "assistant", text: "All good.", reasoning: "Let me look at the buffer. " },
        ]);
    });

    it("keeps separate thinking blocks for separate rounds", async () => {
        stubFetch([
            [
                { t: "thinking", d: "First thought." },
                { t: "tool", callId: "c1", name: "meta", args: {}, status: "running" },
                { t: "tool", callId: "c1", status: "ok", summary: "0 records", result: "{}" },
                { t: "thinking", d: "Second thought." },
                { t: "text", d: "Done." },
                { t: "done" },
            ],
        ]);

        sendMessage("how many?");
        await waitFor(() => !copilotState.running);
        const thinking = currentSession().messages[1].parts.filter((p) => p.t === "thinking");
        expect(thinking).toEqual([
            { t: "thinking", text: "First thought.", done: true },
            { t: "thinking", text: "Second thought.", done: true },
        ]);
    });

    it("sums the turn's token usage in a part at the end of the message and never replays it", async () => {
        stubFetch([
            [
                { t: "text", d: "One." },
                { t: "usage", input: 1200, output: 300, cached: 800, context: 1200, window: 128000 },
                { t: "tool", callId: "c1", name: "meta", args: {}, status: "running" },
                { t: "tool", callId: "c1", status: "ok", summary: "x", result: "{}" },
                { t: "text", d: "Two." },
                { t: "usage", input: 2600, output: 200, cached: 1500, context: 2600, window: 128000 },
                { t: "done" },
            ],
        ]);
        sendMessage("cost?");
        await waitFor(() => !copilotState.running);
        const parts = currentSession().messages[1].parts;
        expect(parts.filter((part) => part.t === "usage")).toHaveLength(1);
        expect(parts[parts.length - 1]).toEqual({
            t: "usage",
            input: 3800,
            output: 500,
            cached: 2300,
            context: 2600,
            window: 128000,
        });
        expect(JSON.stringify(toWireMessages(currentSession().messages))).not.toContain("usage");
    });

    it("compacts the older conversation automatically once a turn fills 30% of the window", async () => {
        expect(COMPACT_AT).toBe(0.3);
        expect(shouldCompact(38400, 128000)).toBe(true);
        expect(shouldCompact(38399, 128000)).toBe(false);
        expect(shouldCompact(10, 0)).toBe(false);

        const { calls } = stubFetch([
            [
                { t: "text", d: "The second answer." },
                { t: "usage", input: 57600, output: 400, cached: 0, context: 57600, window: 128000 },
                { t: "done" },
            ],
        ]);
        const session = currentSession();
        session.messages = [
            { id: "m0", role: "user", parts: [{ t: "text", text: "first question" }], createdAt: 1 },
            { id: "m1", role: "assistant", parts: [{ t: "text", text: "first answer" }], createdAt: 2 },
        ];

        sendMessage("second question");
        await waitFor(() => !copilotState.running);
        await waitFor(() => currentSession().messages[0]?.parts.some((part) => part.t === "summary"));

        const messages = currentSession().messages;
        expect(messages).toHaveLength(3);
        expect(messages[0].parts[0]).toMatchObject({
            t: "summary",
            text: "Earlier: the user asked about errors; records found 3.",
            replaced: 2,
        });
        expect(messages[1].role).toBe("user");
        expect(messages[2].role).toBe("assistant");

        // the summary replays as a user turn on the next request
        const wire = toWireMessages(messages);
        expect(wire[0].role).toBe("user");
        expect(wire[0].text).toContain("earlier conversation was compacted");

        // the compaction request carried the older messages only
        const compactions = calls.filter((call) => call.url.includes("api/ai/compact"));
        expect(compactions).toHaveLength(1);
        expect(compactions[0].body.messages).toEqual([
            { role: "user", text: "first question" },
            { role: "assistant", text: "first answer" },
        ]);
    });

    it("does not compact a session that has no older messages to replace", async () => {
        stubFetch([]);
        const session = currentSession();
        session.messages = [
            { id: "m0", role: "user", parts: [{ t: "text", text: "hi" }], createdAt: 1 },
            { id: "m1", role: "assistant", parts: [{ t: "text", text: "hello" }], createdAt: 2 },
        ];
        await expect(compactSession()).resolves.toBe(false);
        expect(currentSession().messages).toHaveLength(2);
        expect(copilotState.compacting).toBe(false);
    });

    it("leaves the transcript alone when the context stays under 30% of the window", async () => {
        const { calls } = stubFetch([
            [
                { t: "text", d: "The second answer." },
                { t: "usage", input: 30000, output: 400, cached: 0, context: 30000, window: 128000 },
                { t: "done" },
            ],
        ]);
        const session = currentSession();
        session.messages = [
            { id: "m0", role: "user", parts: [{ t: "text", text: "first question" }], createdAt: 1 },
            { id: "m1", role: "assistant", parts: [{ t: "text", text: "first answer" }], createdAt: 2 },
        ];

        sendMessage("second question");
        await waitFor(() => !copilotState.running);
        await new Promise((resolve) => setTimeout(resolve, 80));
        expect(currentSession().messages).toHaveLength(4);
        expect(currentSession().messages.some((message) => message.parts.some((part) => part.t === "summary"))).toBe(false);
        expect(calls.filter((call) => call.url.includes("api/ai/compact"))).toHaveLength(0);
    });

    it("marks a quiet turn as waiting for the model", async () => {
        let push: (frame: any) => void = () => {};
        let closeStream: () => void = () => {};
        const stream = new ReadableStream<Uint8Array>({
            start(controller) {
                const enc = new TextEncoder();
                push = (frame) => controller.enqueue(enc.encode("data: " + JSON.stringify(frame) + "\n\n"));
                closeStream = () => controller.close();
            },
        });
        (globalThis as any).fetch = vi.fn(async () => ({ ok: true, status: 200, body: stream }));

        sendMessage("slow?");
        expect(copilotState.running).toBe(true);
        expect(copilotState.waiting).toBe(false);

        // no event for a moment: the model is being asked
        await new Promise((resolve) => setTimeout(resolve, 800));
        expect(copilotState.waiting).toBe(true);

        // a delta arrives: no longer waiting
        push({ t: "text", d: "Here." });
        await waitFor(() => !copilotState.waiting);
        expect(copilotState.waiting).toBe(false);

        push({ t: "done" });
        closeStream();
        await waitFor(() => !copilotState.running);
        expect(copilotState.waiting).toBe(false);
    });

    it("undo reverts the view and marks the chip", async () => {
        const store = useMainStore();
        store.searchbar = "original";
        stubFetch([
            [
                { t: "view", callId: "v1", props: { q: "level == 1" } },
                { t: "text", d: "ok" },
                { t: "done" },
            ],
        ]);

        sendMessage("show errors");
        await waitFor(() => !copilotState.running);
        expect(store.searchbar).toBe("level == 1");

        undoView("v1");
        expect(store.searchbar).toBe("original");
        const view = currentSession().messages[1].parts.find((p) => p.t === "view");
        expect(view).toMatchObject({ undone: true });
    });

    it("records an error part when the stream fails", async () => {
        (globalThis as any).fetch = vi.fn(async (input: any) => {
            if (String(input).includes("api/ai/chat")) {
                return { ok: false, status: 503, text: async () => JSON.stringify({ error: "The copilot is not configured" }) } as any;
            }
            return { ok: true, status: 200, json: async () => ({ instances: [] }) } as any;
        });

        sendMessage("hi");
        await waitFor(() => !copilotState.running);
        const parts = currentSession().messages[1].parts;
        expect(parts).toEqual([{ t: "error", message: "The copilot is not configured" }]);
    });

    it("refuses to send without an instance and says why", () => {
        const { fetchMock } = stubFetch([[]]);
        copilotState.instance = "";
        copilotState.configError = "no instances";
        sendMessage("hi");
        expect(fetchMock).not.toHaveBeenCalled();
        expect(copilotState.notice).toBe("no instances");
        expect(currentSession().messages).toHaveLength(1);
    });

    it("persists the permission picker", () => {
        setPermission("read");
        expect(JSON.parse(localStorage.getItem("logdy.copilot.prefs") || "{}").permission).toBe("read");
    });
});

describe("copilot rail width", () => {
    beforeEach(() => {
        setActivePinia(createPinia());
        freshState();
    });

    it("clamps the width to the rail's bounds", () => {
        expect(clampCopilotRailWidth(500)).toBe(500);
        expect(clampCopilotRailWidth(10)).toBe(RAIL_WIDTH_MIN);
        expect(clampCopilotRailWidth(9999)).toBe(RAIL_WIDTH_MAX);
        expect(clampCopilotRailWidth(Number.NaN)).toBe(RAIL_WIDTH_DEFAULT);
        expect(clampCopilotRailWidth(500.4)).toBe(500);
        // the window's own bound wins when it is tighter
        expect(clampCopilotRailWidth(600, 450)).toBe(450);
        // a window too narrow for the minimum still yields the minimum
        expect(clampCopilotRailWidth(600, 100)).toBe(RAIL_WIDTH_MIN);
    });

    it("remembers the width across reloads", () => {
        setRailWidth(520);
        expect(copilotState.railWidth).toBe(520);
        expect(JSON.parse(localStorage.getItem("logdy.copilot.prefs") || "{}").railWidth).toBe(520);

        copilotState.loaded = false;
        copilotState.railWidth = RAIL_WIDTH_DEFAULT;
        (globalThis as any).fetch = vi.fn(async () => ({ ok: true, status: 200, json: async () => ({ instances: [] }) }));
        initCopilot();
        expect(copilotState.railWidth).toBe(520);
    });

    it("ignores a corrupt width preference", () => {
        localStorage.setItem("logdy.copilot.prefs", JSON.stringify({ open: true, railWidth: "huge" }));
        copilotState.loaded = false;
        (globalThis as any).fetch = vi.fn(async () => ({ ok: true, status: 200, json: async () => ({ instances: [] }) }));
        initCopilot();
        expect(copilotState.railWidth).toBe(RAIL_WIDTH_DEFAULT);
    });
});

describe("copilot URL", () => {
    const params = () => new URLSearchParams(window.location.search);

    beforeEach(() => {
        setActivePinia(createPinia());
        freshState();
    });

    it("puts the open conversation in the address bar", () => {
        copilotState.currentId = "s-test";
        setOpen(true);
        expect(params().get("copilot")).toBe(copilotState.currentId);
        expect(params().get("copilot_full")).toBeNull();

        setFull(true);
        expect(params().get("copilot_full")).toBe("1");

        setFull(false);
        expect(params().get("copilot_full")).toBeNull();

        newSession();
        expect(params().get("copilot")).toBe(copilotState.currentId);

        setOpen(false);
        expect(params().get("copilot")).toBeNull();
        expect(params().get("copilot_full")).toBeNull();
    });

    it("opens the conversation a ?copilot=<id> link names", async () => {
        stubFetch([], {
            sessions: [{ id: "s-known", title: "saved chat", messages: [], createdAt: 1, updatedAt: 1 }],
        });
        window.history.replaceState(null, "", "/?copilot=s-known&copilot_full=1");
        copilotState.loaded = false;
        initCopilot();
        await waitFor(() => copilotState.sessionsLoaded);

        expect(copilotState.currentId).toBe("s-known");
        expect(copilotState.open).toBe(true);
        expect(copilotState.full).toBe(true);
        expect(copilotState.sessions[0].title).toBe("saved chat");
        expect(copilotState.urlNotice).toBe("");
    });

    it("starts an empty conversation, and says why, for a session the server does not have", async () => {
        stubFetch([], { sessions: [] });
        window.history.replaceState(null, "", "/?copilot=s-elsewhere");
        copilotState.loaded = false;
        initCopilot();
        await waitFor(() => copilotState.sessionsLoaded);

        expect(copilotState.currentId).toBe("s-elsewhere");
        expect(copilotState.open).toBe(true);
        expect(copilotState.full).toBe(false);
        expect(copilotState.sessions[0].id).toBe("s-elsewhere");
        expect(copilotState.sessions[0].messages).toEqual([]);
        expect(copilotState.urlNotice).toContain("not on the server");
        expect(params().get("copilot")).toBe("s-elsewhere");
    });
});

describe("copilot server storage", () => {
    beforeEach(() => {
        setActivePinia(createPinia());
        freshState();
    });

    it("loads the conversations from the server and writes changes back there, not to localStorage", async () => {
        const { calls } = stubFetch([], {
            sessions: [
                {
                    id: "s-server",
                    title: "server chat",
                    messages: [{ id: "m1", role: "user", parts: [{ t: "text", text: "hello" }], createdAt: 1 }],
                    createdAt: 1,
                    updatedAt: 2,
                },
            ],
        });
        copilotState.loaded = false;
        initCopilot();
        await waitFor(() => copilotState.sessionsLoaded);

        expect(copilotState.currentId).toBe("s-server");
        expect(copilotState.sessions[0].title).toBe("server chat");
        expect(copilotState.sessionsEnabled).toBe(true);
        expect(localStorage.getItem("logdy.copilot.sessions")).toBeNull();

        renameSession("s-server", "renamed chat");
        await waitFor(() => calls.some((call) => call.method === "PUT" && call.url.includes("api/ai/sessions/s-server")));
        const put = calls.filter((call) => call.method === "PUT").pop()!;
        expect(put.body.title).toBe("renamed chat");
        expect(put.body.id).toBe("s-server");

        deleteSession("s-server");
        await waitFor(() => calls.some((call) => call.method === "DELETE" && call.url.includes("api/ai/sessions/s-server")));
    });

    it("uploads the old browser-stored conversations to the server once", async () => {
        localStorage.setItem(
            "logdy.copilot.sessions",
            JSON.stringify([
                {
                    id: "s-legacy",
                    title: "old chat",
                    messages: [{ id: "m1", role: "user", parts: [{ t: "text", text: "legacy" }], createdAt: 1 }],
                    createdAt: 1,
                    updatedAt: 2,
                },
            ])
        );
        const { calls } = stubFetch([], { sessions: [] });
        copilotState.loaded = false;
        initCopilot();
        await waitFor(() => copilotState.sessionsLoaded);
        await waitFor(() => calls.some((call) => call.method === "PUT" && call.url.includes("api/ai/sessions/s-legacy")));

        expect(copilotState.sessions[0].id).toBe("s-legacy");
        expect(localStorage.getItem("logdy.copilot.sessions")).toBeNull();
        const put = calls.filter((call) => call.method === "PUT").pop()!;
        expect(put.body.title).toBe("old chat");
    });

    it("keeps the transcript in memory only when the server disables conversation storage", async () => {
        const { calls } = stubFetch([], { sessionsEnabled: false, sessions: [] });
        copilotState.loaded = false;
        initCopilot();
        await waitFor(() => copilotState.sessionsLoaded);

        expect(copilotState.sessionsEnabled).toBe(false);
        renameSession(copilotState.currentId, "local only");
        await new Promise((resolve) => setTimeout(resolve, 320));
        expect(calls.filter((call) => call.method === "PUT")).toHaveLength(0);
        expect(localStorage.getItem("logdy.copilot.sessions")).toBeNull();
    });

    it("keeps the memory in step with the server list and the agent's updates", async () => {
        const { calls } = stubFetch([], { memory: { points: ["prefers desc", "host trader"] } });
        copilotState.loaded = false;
        initCopilot();
        await waitFor(() => copilotState.memory.points.length === 2);

        expect(copilotState.memory.enabled).toBe(true);
        expect(copilotState.memory.text).toBe("- prefers desc\n- host trader");

        // the user's edit (replace) goes to the server
        const error = await saveMemoryText("- one\n- two");
        expect(error).toBe("");
        expect(copilotState.memory.points).toEqual(["one", "two"]);
        const post = calls.filter((call) => call.method === "POST" && call.url.includes("api/ai/memory")).pop()!;
        expect(post.body).toEqual({ mode: "replace", content: "- one\n- two" });

        const cleared = await clearMemory();
        expect(cleared).toBe("");
        expect(copilotState.memory.points).toEqual([]);

        // the agent's memory_update arrives as a memory event
        stubFetch([[{ t: "memory", callId: "c1", points: ["agent note"] }, { t: "text", d: "saved." }, { t: "done" }]]);
        sendMessage("remember this");
        await waitFor(() => !copilotState.running);
        expect(copilotState.memory.points).toEqual(["agent note"]);
        expect(copilotState.memory.text).toBe("- agent note");
    });
});

describe("copilot record context", () => {
    beforeEach(() => {
        setActivePinia(createPinia());
        freshState();
        vi.restoreAllMocks();
    });

    it("attaches a record (text, seq, time and source) to the next message", async () => {
        const { calls } = stubFetch([[{ t: "text", d: "ok" }, { t: "done" }], [{ t: "text", d: "again" }, { t: "done" }]]);
        const msg: any = {
            id: "m-1",
            seq: 42,
            log_type: 1,
            content: "level=error boom",
            ts: 1700000000000,
            origin: { file: "/var/log/app.log" },
        };
        expect(attachRecord(msg)).toBe(true);
        expect(attachRecord(msg)).toBe(false); // the same record is not attached twice
        expect(copilotState.attachments).toHaveLength(1);

        attachRecord({ id: "m-2", log_type: 1, content: "other", seq: 43 } as any);
        expect(copilotState.attachments).toHaveLength(2);
        removeAttachment(1);
        expect(copilotState.attachments.map((a) => a.seq)).toEqual([42]);
        attachRecord({ id: "m-2", log_type: 1, content: "other", seq: 43 } as any);

        sendMessage("what is this?");
        expect(copilotState.attachments).toHaveLength(0); // the attachments belong to the message sent
        await waitFor(() => !copilotState.running);
        const chat = calls.filter((c) => c.url.includes("api/ai/chat"));
        expect(chat).toHaveLength(1);
        expect(chat[0].body.context.records).toEqual([
            { seq: 42, ts: 1700000000000, source: "/var/log/app.log", text: "level=error boom" },
            { seq: 43, text: "other" },
        ]);

        // the next message carries no records
        sendMessage("and now?");
        await waitFor(() => !copilotState.running);
        const after = calls.filter((c) => c.url.includes("api/ai/chat"));
        expect(after).toHaveLength(2);
        expect(after[1].body.context.records).toBeUndefined();
    });

    it("keeps the attached records across a confirmation resume", async () => {
        const frames = [
            { t: "tool", callId: "c1", name: "buffer_reset", args: {}, status: "running" },
            { t: "confirm", callId: "c1", name: "buffer_reset", title: "Reset?", detail: "" },
            { t: "awaiting" },
        ];
        const resumed = [{ t: "text", d: "Done." }, { t: "done" }];
        const { calls } = stubFetch([frames, resumed]);
        attachRecord({ id: "m1", log_type: 1, content: "boom", seq: 7 } as any);
        sendMessage("reset after reading this record");
        await waitFor(() => !copilotState.running);

        resumeToolCall("c1", true);
        await waitFor(() => !copilotState.running);
        const chat = calls.filter((c) => c.url.includes("api/ai/chat"));
        expect(chat).toHaveLength(2);
        expect(chat[0].body.context.records).toEqual([{ seq: 7, text: "boom" }]);
        expect(chat[1].body.context.records).toEqual([{ seq: 7, text: "boom" }]);
    });

    it("keeps at most five attachments and refuses an empty record", () => {
        for (let i = 1; i <= 6; i++) {
            attachRecord({ id: `m${i}`, log_type: 1, content: `line ${i}`, seq: i } as any);
        }
        expect(copilotState.attachments).toHaveLength(5);
        expect(copilotState.attachments[0].seq).toBe(2); // the oldest dropped off
        expect(copilotState.attachments[4].seq).toBe(6);
        expect(attachRecord({ id: "e", log_type: 1, content: "", seq: 99 } as any)).toBe(false);
    });
});

describe("copilot usage", () => {
    beforeEach(() => {
        setActivePinia(createPinia());
        freshState();
        vi.restoreAllMocks();
    });

    it("adds each completion to today's counter and shows the cost in the turn's usage part", async () => {
        stubFetch([
            [
                { t: "text", d: "hi" },
                { t: "usage", input: 1000, output: 200, cached: 0, context: 1000, window: 128000, cost: 0.02 },
                { t: "usage", input: 500, output: 100, cached: 50, context: 500, window: 128000, cost: 0.01 },
                { t: "done" },
            ],
        ]);
        sendMessage("hi");
        await waitFor(() => !copilotState.running);

        expect(copilotState.usage.input).toBe(1500);
        expect(copilotState.usage.output).toBe(300);
        expect(copilotState.usage.cached).toBe(50);
        expect(copilotState.usage.calls).toBe(2);
        expect(copilotState.usage.cost).toBeCloseTo(0.03, 9);
        expect(copilotState.usage.day).toMatch(/^\d{4}-\d{2}-\d{2}$/);

        const part = currentSession().messages[1].parts.find((p) => p.t === "usage");
        expect(part).toMatchObject({ input: 1500, output: 300, cached: 50 });
        expect((part as any).cost).toBeCloseTo(0.03, 9);
    });

    it("loads today's ledger and the budget from the config endpoint", async () => {
        const usage = { day: "2026-12-29", input: 5000, output: 400, cached: 100, calls: 2, cost: 0.5, budget: 5 };
        stubFetch([], { usage });
        await refreshInstances();
        expect(copilotState.usage).toEqual(usage);
    });
});
