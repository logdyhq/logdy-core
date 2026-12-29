import type {
    CopilotEvent,
    CopilotInstance,
    CopilotMemory,
    CopilotSession,
    CopilotUsageInfo,
    CopilotWireMessage,
    CopilotWireRequest,
} from "./types";

/** The copilot's endpoints, under the UI's own prefix. */

const copilotUrl = (path: string, password: string): string => {
    const url = new URL(path, window.location.href);
    if (password) url.searchParams.set("password", password);
    return url.toString();
};

const errorFrom = async (res: Response): Promise<string> => {
    const text = await res.text().catch(() => "");
    try {
        const parsed = JSON.parse(text) as { error?: string };
        if (parsed && typeof parsed.error === "string" && parsed.error) return parsed.error;
    } catch {
        // not JSON: fall through with the raw body
    }
    return text || `The copilot endpoint answered ${res.status}`;
};

/** The instances the server has configured: names and models only. */
export const normalizeCopilotUsage = (body: any): CopilotUsageInfo => ({
    day: typeof body?.day === "string" ? body.day : "",
    input: Number(body?.input) || 0,
    output: Number(body?.output) || 0,
    cached: Number(body?.cached) || 0,
    calls: Number(body?.calls) || 0,
    cost: Number(body?.cost) || 0,
    budget: Number(body?.budget) || 0,
});

export const fetchCopilotConfig = async (
    password: string,
    signal?: AbortSignal
): Promise<{ instances: CopilotInstance[]; usage?: CopilotUsageInfo }> => {
    const res = await fetch(copilotUrl("api/ai/config", password), { signal });
    if (!res.ok) throw new Error(await errorFrom(res));
    const body = (await res.json()) as { instances?: CopilotInstance[]; usage?: any };
    return {
        instances: Array.isArray(body.instances) ? body.instances : [],
        ...(body.usage ? { usage: normalizeCopilotUsage(body.usage) } : {}),
    };
};

/**
 * Runs one turn and feeds the typed event frames to `onEvent` as they arrive.
 * The stream ends at `done`, `error`, or `awaiting` (the turn paused on a
 * confirmation; the next request carries the answer).
 */
export const streamCopilotTurn = async (
    body: CopilotWireRequest,
    password: string,
    onEvent: (event: CopilotEvent) => void,
    signal: AbortSignal
): Promise<void> => {
    const res = await fetch(copilotUrl("api/ai/chat", password), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
        signal,
    });
    if (!res.ok) throw new Error(await errorFrom(res));
    if (!res.body) throw new Error("The copilot answered without a stream");

    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";

    const flushFrame = (frame: string) => {
        for (const line of frame.split("\n")) {
            if (!line.startsWith("data:")) continue;
            const payload = line.slice("data:".length).trim();
            if (!payload) continue;
            try {
                onEvent(JSON.parse(payload) as CopilotEvent);
            } catch {
                // a frame that is not JSON is not part of the contract
            }
        }
    };

    for (;;) {
        const { value, done } = await reader.read();
        if (done) break;
        buffer += decoder.decode(value, { stream: true });
        let cut = buffer.indexOf("\n\n");
        while (cut >= 0) {
            flushFrame(buffer.slice(0, cut));
            buffer = buffer.slice(cut + 2);
            cut = buffer.indexOf("\n\n");
        }
    }
    if (buffer.trim()) flushFrame(buffer);
};

/**
 * Asks the model for a dense summary of the conversation the browser is about
 * to replace with it (automatic compaction). The server stays stateless: it
 * receives the older wire messages, asks the configured instance and answers
 * with the summary.
 */
export const requestCopilotCompaction = async (
    instance: string,
    messages: CopilotWireMessage[],
    password: string,
    signal?: AbortSignal
): Promise<{ summary: string; usage?: { input?: number; output?: number; cached?: number } }> => {
    const res = await fetch(copilotUrl("api/ai/compact", password), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ instance, messages }),
        signal,
    });
    if (!res.ok) throw new Error(await errorFrom(res));
    const body = (await res.json()) as { summary?: string; usage?: { input?: number; output?: number; cached?: number } };
    if (!body || typeof body.summary !== "string" || !body.summary.trim()) {
        throw new Error("The copilot endpoint answered without a summary");
    }
    return { summary: body.summary, usage: body.usage };
};

/** The copilot's conversations, kept on the server (api/ai/sessions). */
export const fetchCopilotSessions = async (
    password: string,
    signal?: AbortSignal
): Promise<{ enabled: boolean; sessions: CopilotSession[] }> => {
    const res = await fetch(copilotUrl("api/ai/sessions", password), { signal });
    if (!res.ok) throw new Error(await errorFrom(res));
    const body = (await res.json()) as { enabled?: boolean; sessions?: CopilotSession[] };
    return { enabled: Boolean(body.enabled), sessions: Array.isArray(body.sessions) ? body.sessions : [] };
};

export const saveCopilotSession = async (session: CopilotSession, password: string): Promise<void> => {
    const res = await fetch(copilotUrl(`api/ai/sessions/${encodeURIComponent(session.id)}`, password), {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(session),
    });
    if (!res.ok) throw new Error(await errorFrom(res));
};

export const deleteCopilotSession = async (id: string, password: string): Promise<void> => {
    const res = await fetch(copilotUrl(`api/ai/sessions/${encodeURIComponent(id)}`, password), { method: "DELETE" });
    if (!res.ok) throw new Error(await errorFrom(res));
};

export const normalizeCopilotMemory = (body: any): CopilotMemory => ({
    enabled: Boolean(body?.enabled),
    points: Array.isArray(body?.points) ? body.points.map(String) : [],
    text: typeof body?.text === "string" ? body.text : "",
    updatedAt: Number(body?.updatedAt) || 0,
    maxPoints: Number(body?.maxPoints) || 20,
    maxBytes: Number(body?.maxBytes) || 16384,
});

/** The shared memory the agent keeps across conversations (api/ai/memory). */
export const fetchCopilotMemory = async (password: string, signal?: AbortSignal): Promise<CopilotMemory> => {
    const res = await fetch(copilotUrl("api/ai/memory", password), { signal });
    if (!res.ok) throw new Error(await errorFrom(res));
    return normalizeCopilotMemory(await res.json());
};

export const saveCopilotMemory = async (mode: "replace" | "append", content: string, password: string): Promise<CopilotMemory> => {
    const res = await fetch(copilotUrl("api/ai/memory", password), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ mode, content }),
    });
    if (!res.ok) throw new Error(await errorFrom(res));
    return normalizeCopilotMemory(await res.json());
};
