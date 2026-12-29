import { reactive } from "vue";
import { useMainStore } from "../store";
import {
    deleteCopilotSession,
    fetchCopilotConfig,
    fetchCopilotMemory,
    fetchCopilotSessions,
    requestCopilotCompaction,
    saveCopilotMemory,
    saveCopilotSession,
    streamCopilotTurn,
} from "./api";
import {
    toWireMessages,
    type CopilotEvent,
    type CopilotInstance,
    type CopilotMemory,
    type CopilotMessage,
    type CopilotPart,
    type CopilotRecordAttachment,
    type CopilotSession,
    type CopilotToolStatus,
    type CopilotUsageInfo,
    type CopilotViewSnapshot,
    type CopilotWireContext,
    type CopilotWireRequest,
} from "./types";
import type { Message } from "../types";

/**
 * The copilot's client state: sessions (the transcript is the state — the
 * server keeps none), the pickers (instance, access) and the one running turn.
 * Everything lives in this browser and survives a reload; the model
 * conversation is replayed from the transcript on every request.
 */

const STORAGE_PREFS = "logdy.copilot.prefs";
// the conversations used to live here; they are on the server now and this
// key is only read once to carry an old browser's history over
const LEGACY_SESSIONS_KEY = "logdy.copilot.sessions";
const MAX_SESSIONS = 30;
const MAX_MESSAGES = 400;

/** The rail's width bounds, in px. */
export const RAIL_WIDTH_DEFAULT = 400;
export const RAIL_WIDTH_MIN = 320;
export const RAIL_WIDTH_MAX = 760;

/**
 * The rail's width, clamped to the bounds and optionally to a maximum the
 * caller derives from the window. A non-number (a corrupt preference) is the
 * default width.
 */
export const clampCopilotRailWidth = (width: number, max: number = RAIL_WIDTH_MAX): number => {
    if (typeof width !== "number" || !Number.isFinite(width)) {
        return RAIL_WIDTH_DEFAULT;
    }
    const upper = Math.max(RAIL_WIDTH_MIN, Math.min(RAIL_WIDTH_MAX, max));
    return Math.min(upper, Math.max(RAIL_WIDTH_MIN, Math.round(width)));
};

export const copilotState = reactive({
    /** true once the persisted sessions and preferences were read */
    loaded: false,
    /** the rail is visible */
    open: false,
    /** the rail is expanded to the whole window */
    full: false,
    /** the docked rail's width in px; the handle on its left edge changes it */
    railWidth: RAIL_WIDTH_DEFAULT,
    sessions: [] as CopilotSession[],
    currentId: "",
    instances: [] as CopilotInstance[],
    instance: "",
    permission: "full" as "full" | "read",
    running: false,
    /** what the picker/configuration says (no instance, bad config, …) */
    notice: "",
    /** a request was refused because the server has no instance configured */
    configError: "",
    /** the URL named a conversation this browser does not have (sessions are local) */
    urlNotice: "",
    /** what a long turn is doing between segments: "continuing — N tool calls so far" */
    progress: "",
    /** the turn is running and no event has arrived for a moment: waiting for the model */
    waiting: false,
    /** the older conversation is being summarized (automatic compaction) */
    compacting: false,
    /** the server answered the conversations request (or it failed): the initial load is done */
    sessionsLoaded: false,
    /** conversations are kept on the server (--ai-sessions); false = this tab's memory only */
    sessionsEnabled: true,
    /** the shared memory the agent keeps across conversations (api/ai/memory) */
    memory: {
        enabled: false,
        points: [],
        text: "",
        updatedAt: 0,
        maxPoints: 20,
        maxBytes: 16384,
    } as CopilotMemory,
    /** records attached to the next message (row menu / record drawer) */
    attachments: [] as CopilotRecordAttachment[],
    /** today's usage ledger and the daily budget (api/ai/config) */
    usage: {
        day: "",
        input: 0,
        output: 0,
        cached: 0,
        calls: 0,
        cost: 0,
        budget: 0,
    } as CopilotUsageInfo,
    /** the view an undo snapshot belongs to, by callId */
    undoCallId: "",
});

let idCounter = 0;
const newId = (prefix: string): string =>
    `${prefix}-${Date.now().toString(36)}-${(idCounter++).toString(36)}-${Math.random().toString(36).slice(2, 6)}`;

const createSession = (): CopilotSession => ({
    id: newId("s"),
    title: "",
    messages: [],
    createdAt: Date.now(),
    updatedAt: Date.now(),
});

export const currentSession = (): CopilotSession => {
    let session = copilotState.sessions.find((item) => item.id === copilotState.currentId);
    if (!session) {
        session = createSession();
        copilotState.sessions.unshift(session);
        copilotState.currentId = session.id;
    }
    return session;
};

/** The adapter reads the current transcript without creating a session. */
export const currentMessages = (): CopilotMessage[] =>
    copilotState.sessions.find((item) => item.id === copilotState.currentId)?.messages ?? [];

/** The list of sessions as the thread list adapter wants it. */
export const sessionList = () =>
    copilotState.sessions
        .filter((session) => !session.archived)
        .map((session) => ({
            id: session.id,
            status: "regular" as const,
            title: session.title || "New chat",
        }));

/* --- change notification -------------------------------------------------- */

type Listener = () => void;
let listeners: Listener[] = [];
let notifyQueued = false;

export const onCopilotChange = (listener: Listener): (() => void) => {
    listeners.push(listener);
    return () => {
        listeners = listeners.filter((item) => item !== listener);
    };
};

/** Coalesces the stream's events into one runtime sync per microtask. */
const notify = () => {
    if (notifyQueued) return;
    notifyQueued = true;
    queueMicrotask(() => {
        notifyQueued = false;
        for (const listener of listeners) listener();
    });
};

/* --- persistence ----------------------------------------------------------- */

const persistPrefs = () => {
    try {
        localStorage.setItem(
            STORAGE_PREFS,
            JSON.stringify({
                open: copilotState.open,
                full: copilotState.full,
                instance: copilotState.instance,
                permission: copilotState.permission,
                railWidth: copilotState.railWidth,
            })
        );
    } catch {
        // storage may be unavailable (private mode, quota): the session is still in memory
    }
};

// The conversations live on the server (api/ai/sessions): a change is written
// through per session, debounced, one write after another so the last write
// always carries the latest transcript. With --ai-sessions=false the server
// says so and the transcript stays in this tab's memory only.
const SAVE_DELAY_MS = 250;
const saveTimers = new Map<string, ReturnType<typeof setTimeout>>();
let saveChain: Promise<void> = Promise.resolve();

const snapshot = (value: unknown): any => JSON.parse(JSON.stringify(value));

const writeSessionRemote = (session: CopilotSession) => {
    const payload = snapshot({ ...session, messages: session.messages.slice(-MAX_MESSAGES) }) as CopilotSession;
    saveChain = saveChain.then(async () => {
        try {
            await saveCopilotSession(payload, useMainStore().getPassword());
        } catch (error) {
            copilotState.notice = `Could not save the conversation: ${error instanceof Error ? error.message : String(error)}`;
            notify();
        }
    });
};

/** Persists the transcript of one session to the server (debounced per session). */
const persistSession = (session?: CopilotSession) => {
    persistPrefs();
    if (!copilotState.sessionsEnabled) return;
    const target = session ?? currentSession();
    if (!target) return;
    const pending = saveTimers.get(target.id);
    if (pending) clearTimeout(pending);
    saveTimers.set(target.id, setTimeout(() => {
        saveTimers.delete(target.id);
        writeSessionRemote(target);
    }, SAVE_DELAY_MS));
};

const removeSessionRemote = (id: string) => {
    if (!copilotState.sessionsEnabled) return;
    const pending = saveTimers.get(id);
    if (pending) {
        clearTimeout(pending);
        saveTimers.delete(id);
    }
    saveChain = saveChain.then(async () => {
        try {
            await deleteCopilotSession(id, useMainStore().getPassword());
        } catch (error) {
            copilotState.notice = `Could not delete the conversation: ${error instanceof Error ? error.message : String(error)}`;
            notify();
        }
    });
};

const looksLikeSession = (value: any): value is CopilotSession =>
    value && typeof value === "object" && typeof value.id === "string" && Array.isArray(value.messages);

/* --- the address bar ------------------------------------------------------- */

/**
 * The open conversation is addressable: ?copilot=<session id> (plus
 * copilot_full=1 in full screen). Sessions live in this browser's storage, so
 * the URL opens the conversation where it was written — a link to a session
 * another browser does not have starts an empty one and says so.
 */
const syncCopilotUrl = () => {
    if (typeof window === "undefined" || typeof window.history?.replaceState !== "function") return;
    const url = new URL(window.location.href);
    if (copilotState.open && copilotState.currentId) {
        url.searchParams.set("copilot", copilotState.currentId);
        if (copilotState.full) url.searchParams.set("copilot_full", "1");
        else url.searchParams.delete("copilot_full");
    } else {
        url.searchParams.delete("copilot");
        url.searchParams.delete("copilot_full");
    }
    if (url.href !== window.location.href) {
        window.history.replaceState(window.history.state, "", url.href);
    }
};

/** Reads ?copilot=<id> (and copilot_full) from the page URL at startup. */
const applyCopilotUrl = () => {
    if (typeof window === "undefined") return;
    const params = new URLSearchParams(window.location.search);
    const id = params.get("copilot");
    if (!id) return;
    let session = copilotState.sessions.find((item) => item.id === id);
    if (!session) {
        session = { ...createSession(), id };
        copilotState.sessions.unshift(session);
        copilotState.urlNotice = "This conversation is not on the server — it may have been deleted or come from another Logdy instance, so this one starts empty.";
    }
    copilotState.currentId = id;
    copilotState.open = true;
    copilotState.full = params.get("copilot_full") === "1";
};

/**
 * One-time migration: a browser that still has the old localStorage
 * conversations (the server has none yet) uploads them once and forgets the
 * key. The transcript is the server's now.
 */
const migrateLegacySessions = (): CopilotSession[] => {
    try {
        const raw = localStorage.getItem(LEGACY_SESSIONS_KEY);
        if (!raw) return [];
        localStorage.removeItem(LEGACY_SESSIONS_KEY);
        const stored = JSON.parse(raw);
        if (!Array.isArray(stored)) return [];
        const sessions = stored
            .filter(looksLikeSession)
            .slice(0, MAX_SESSIONS)
            .map((session) => ({ ...session, messages: (session.messages || []).slice(-MAX_MESSAGES) }));
        for (const session of sessions) writeSessionRemote(session);
        return sessions;
    } catch {
        return [];
    }
};

/** Loads the conversations the server keeps (api/ai/sessions). */
const loadSessions = async () => {
    const main = useMainStore();
    try {
        const result = await fetchCopilotSessions(main.getPassword());
        copilotState.sessionsEnabled = result.enabled;
        if (result.enabled) {
            const loaded = result.sessions.filter(looksLikeSession).slice(0, MAX_SESSIONS);
            for (const session of loaded) {
                session.messages = (session.messages || []).slice(-MAX_MESSAGES);
            }
            if (loaded.length > 0) copilotState.sessions = loaded;
            else {
                const migrated = migrateLegacySessions();
                if (migrated.length > 0) copilotState.sessions = migrated;
            }
        }
    } catch (error) {
        copilotState.notice = `Could not load the conversations: ${error instanceof Error ? error.message : String(error)}`;
    }
    applyCopilotUrl();
    if (copilotState.sessions.length === 0) copilotState.sessions.push(createSession());
    const current = copilotState.sessions.find((session) => session.id === copilotState.currentId);
    if (!current || current.archived) copilotState.currentId = nextActiveSession();
    copilotState.sessionsLoaded = true;
    syncCopilotUrl();
    notify();
};

/** Loads the shared memory (api/ai/memory) — the agent edits the same list. */
export const loadMemory = async () => {
    const main = useMainStore();
    try {
        copilotState.memory = await fetchCopilotMemory(main.getPassword());
        notify();
    } catch {
        // the panel shows the feature as unavailable; a turn still works
    }
};

/** Saves the memory text (the user's edit): returns "" or the error. */
export const saveMemoryText = async (content: string): Promise<string> => {
    try {
        copilotState.memory = await saveCopilotMemory("replace", content, useMainStore().getPassword());
        notify();
        return "";
    } catch (error) {
        return error instanceof Error ? error.message : String(error);
    }
};

export const clearMemory = async (): Promise<string> => saveMemoryText("");

/** Reads the saved preferences, then loads the server's sessions, memory and instances. */
export const initCopilot = () => {
    if (copilotState.loaded) return;
    copilotState.loaded = true;

    try {
        const prefs = JSON.parse(localStorage.getItem(STORAGE_PREFS) || "null");
        if (prefs && typeof prefs === "object") {
            copilotState.open = Boolean(prefs.open);
            copilotState.full = Boolean(prefs.full);
            if (typeof prefs.instance === "string") copilotState.instance = prefs.instance;
            copilotState.permission = prefs.permission === "read" ? "read" : "full";
            if (typeof prefs.railWidth === "number") {
                copilotState.railWidth = clampCopilotRailWidth(prefs.railWidth);
            }
        }
    } catch {
        // corrupt storage: start clean
    }

    if (copilotState.sessions.length === 0) copilotState.sessions.push(createSession());
    if (!copilotState.sessions.some((session) => session.id === copilotState.currentId)) {
        copilotState.currentId = copilotState.sessions[0].id;
    }
    notify();
    void loadSessions();
    void loadMemory();
    void refreshInstances();
};

/** Re-reads the server's instances (after a config change, or on first open). */
export const refreshInstances = async () => {
    const main = useMainStore();
    try {
        const config = await fetchCopilotConfig(main.getPassword());
        const instances = config.instances;
        copilotState.instances = instances;
        if (config.usage) copilotState.usage = config.usage;
        if (!instances.some((instance) => instance.name === copilotState.instance)) {
            copilotState.instance = instances[0]?.name ?? "";
        }
        copilotState.configError =
            instances.length === 0
                ? "The copilot is not configured. Start Logdy with --ai-instances (env LOGDY_AI_INSTANCES): a JSON array of {name, baseURL, model, apiKey}."
                : "";
    } catch (error) {
        copilotState.instances = [];
        copilotState.configError = error instanceof Error ? error.message : String(error);
    }
    notify();
};

/* --- preferences ----------------------------------------------------------- */

export const setInstance = (name: string) => {
    copilotState.instance = name;
    persistPrefs();
    notify();
};

export const setPermission = (permission: "full" | "read") => {
    copilotState.permission = permission;
    persistPrefs();
    notify();
};

export const setOpen = (open: boolean) => {
    copilotState.open = open;
    if (!open) copilotState.full = false;
    persistPrefs();
    syncCopilotUrl();
    notify();
};

export const setFull = (full: boolean) => {
    copilotState.full = full;
    if (full) copilotState.open = true;
    persistPrefs();
    syncCopilotUrl();
    notify();
};

/** The rail's width, from the drag handle or the keyboard; remembered. */
export const setRailWidth = (width: number, max: number = RAIL_WIDTH_MAX) => {
    copilotState.railWidth = clampCopilotRailWidth(width, max);
    persistPrefs();
    notify();
};

/** Writes the width without re-syncing the runtime (for a running drag). */
export const previewRailWidth = (width: number, max: number = RAIL_WIDTH_MAX) => {
    copilotState.railWidth = clampCopilotRailWidth(width, max);
};

export const commitRailWidth = () => {
    persistPrefs();
};

/* --- sessions -------------------------------------------------------------- */

export const newSession = () => {
    const session = createSession();
    copilotState.sessions.unshift(session);
    copilotState.currentId = session.id;
    // the cap drops the oldest: the server keeps the files, so delete them too
    const dropped = copilotState.sessions.slice(MAX_SESSIONS);
    copilotState.sessions = copilotState.sessions.slice(0, MAX_SESSIONS);
    for (const old of dropped) removeSessionRemote(old.id);
    copilotState.urlNotice = "";
    persistPrefs();
    syncCopilotUrl();
    notify();
};

export const selectSession = (id: string) => {
    if (!copilotState.sessions.some((session) => session.id === id)) return;
    copilotState.currentId = id;
    copilotState.urlNotice = "";
    persistPrefs();
    syncCopilotUrl();
    notify();
};

/** The next session to show when the current one leaves: an active one, or a fresh one. */
const nextActiveSession = (): string => {
    const active = copilotState.sessions.find((session) => !session.archived);
    if (active) return active.id;
    const fresh = createSession();
    copilotState.sessions.unshift(fresh);
    return fresh.id;
};

export const deleteSession = (id: string) => {
    copilotState.sessions = copilotState.sessions.filter((session) => session.id !== id);
    if (copilotState.sessions.length === 0) copilotState.sessions.push(createSession());
    if (copilotState.currentId === id) copilotState.currentId = nextActiveSession();
    copilotState.urlNotice = "";
    removeSessionRemote(id);
    persistPrefs();
    syncCopilotUrl();
    notify();
};

/** Renames a session: the title is what the sidebar and the header show. */
export const renameSession = (id: string, title: string) => {
    const session = copilotState.sessions.find((item) => item.id === id);
    if (!session) return;
    session.title = title.trim().replace(/\s+/g, " ").slice(0, 80);
    session.updatedAt = Date.now();
    persistSession(session);
    notify();
};

/** Archives a session: it leaves the active list (Archived shows it again). */
export const archiveSession = (id: string) => {
    const session = copilotState.sessions.find((item) => item.id === id);
    if (!session || session.archived) return;
    session.archived = true;
    if (copilotState.currentId === id) {
        copilotState.currentId = nextActiveSession();
        syncCopilotUrl();
    }
    persistSession(session);
    notify();
};

export const unarchiveSession = (id: string) => {
    const session = copilotState.sessions.find((item) => item.id === id);
    if (!session || !session.archived) return;
    session.archived = false;
    persistSession(session);
    notify();
};

/* --- automatic compaction -------------------------------------------------- */

/**
 * When a turn's prompt fills this share of the model's context window the
 * older conversation is summarized automatically: the older messages are
 * replaced by one summary message, so the next turn replays the summary
 * instead of the whole history. The newest exchange stays verbatim.
 */
export const COMPACT_AT = 0.3;
const COMPACT_KEEP = 2;

let compaction: Promise<boolean> | null = null;

/** True when a usage reading is past the compaction threshold. */
export const shouldCompact = (context: number, window: number): boolean =>
    window > 0 && context >= window * COMPACT_AT && context > 0;

/**
 * Summarizes the older messages of the current session and replaces them with
 * one summary message. Returns whether the transcript was compacted; a
 * failure leaves the transcript as it was and says why in the notice.
 */
export const compactSession = (): Promise<boolean> => {
    if (compaction) return compaction;
    compaction = doCompact().finally(() => {
        compaction = null;
    });
    return compaction;
};

const doCompact = async (): Promise<boolean> => {
    if (copilotState.running || !copilotState.instance) return false;
    const session = currentSession();
    if (session.messages.length <= COMPACT_KEEP) return false;
    const keep = session.messages.slice(-COMPACT_KEEP);
    const older = session.messages.slice(0, session.messages.length - COMPACT_KEEP);
    const wire = toWireMessages(older);
    if (wire.length === 0) return false;

    copilotState.compacting = true;
    notify();
    try {
        const main = useMainStore();
        const { summary } = await requestCopilotCompaction(copilotState.instance, wire, main.getPassword());
        const message: CopilotMessage = {
            id: newId("m"),
            role: "assistant",
            parts: [{ t: "summary", text: summary, replaced: older.length, at: Date.now() }],
            createdAt: Date.now(),
        };
        session.messages = [message, ...keep];
        session.updatedAt = Date.now();
        copilotState.notice = "";
        persistSession(session);
        return true;
    } catch (error) {
        copilotState.notice = `Context compaction failed: ${error instanceof Error ? error.message : String(error)}`;
        return false;
    } finally {
        copilotState.compacting = false;
        notify();
    }
};

/** After a turn: compact when its prompt filled too much of the window. */
const maybeCompact = (assistant: CopilotMessage) => {
    let usage: Extract<CopilotPart, { t: "usage" }> | undefined;
    for (let index = assistant.parts.length - 1; index >= 0; index--) {
        const part = assistant.parts[index];
        if (part.t === "usage") {
            usage = part;
            break;
        }
    }
    if (!usage || !shouldCompact(usage.context, usage.window)) return;
    void compactSession();
};

/* --- the turn -------------------------------------------------------------- */

let abort: AbortController | null = null;

// Waiting for the model: a running turn that has not seen an event for a
// moment (the provider is thinking, the next round has not streamed yet) shows
// the indicator in the chat. Every event is activity; the check runs while a
// turn is live and stops with it.
const WAITING_AFTER_MS = 450;
const WAITING_TICK_MS = 150;
let lastActivityAt = 0;
let waitingWatch: ReturnType<typeof setInterval> | undefined;

const touchActivity = () => {
    lastActivityAt = Date.now();
    if (copilotState.waiting) {
        copilotState.waiting = false;
        notify();
    }
};

const watchWaiting = () => {
    if (waitingWatch !== undefined) return;
    waitingWatch = setInterval(() => {
        const waiting = copilotState.running && Date.now() - lastActivityAt >= WAITING_AFTER_MS;
        if (waiting !== copilotState.waiting) {
            copilotState.waiting = waiting;
            notify();
        }
    }, WAITING_TICK_MS);
};

const stopWaitingWatch = () => {
    if (waitingWatch !== undefined) {
        clearInterval(waitingWatch);
        waitingWatch = undefined;
    }
    copilotState.waiting = false;
};

/* --- attached records ------------------------------------------------------ */

const MAX_ATTACHMENTS = 5;
// The records attached when the current message was sent: replayed with
// every segment of that turn (and the confirmation resumes) so "this record"
// keeps meaning the same thing.
let pendingRecords: CopilotRecordAttachment[] = [];

/** The attachment the wire carries for a record: its text and where it came from. */
export const recordAttachment = (msg: Message): CopilotRecordAttachment => {
    const origin = msg.origin;
    const source = origin?.file || origin?.source || origin?.service || origin?.unit || origin?.container || "";
    const content = msg.content || "";
    const text = content.length > 4000 ? content.slice(0, 3999) + "…" : content;
    return {
        ...(msg.seq ? { seq: msg.seq } : {}),
        ...(msg.ts ? { ts: msg.ts } : {}),
        ...(source ? { source } : {}),
        text,
    };
};

/** Attaches a record to the next message (from the row menu or the drawer). */
export const attachRecord = (msg: Message): boolean => {
    const attachment = recordAttachment(msg);
    if (!attachment.text) return false;
    const duplicate = copilotState.attachments.some(
        (item) => item.text === attachment.text && (item.seq ?? 0) === (attachment.seq ?? 0)
    );
    if (duplicate) return false;
    if (copilotState.attachments.length >= MAX_ATTACHMENTS) {
        copilotState.attachments.shift();
    }
    copilotState.attachments.push(attachment);
    notify();
    return true;
};

export const removeAttachment = (index: number) => {
    copilotState.attachments.splice(index, 1);
    notify();
};

/** The request context: the current view plus the records attached to this message. */
const requestContext = (): CopilotWireContext => {
    const context = useMainStore().copilotContext() as CopilotWireContext;
    if (pendingRecords.length > 0) {
        context.records = pendingRecords.map((item) => ({ ...item }));
    }
    return context;
};

/* --- today's usage --------------------------------------------------------- */

/** The local calendar day, the key the ledger uses. */
const todayKey = (): string => {
    const now = new Date();
    const pad = (value: number) => String(value).padStart(2, "0");
    return `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`;
};

/** Adds one completion to today's counter; the server keeps the ledger too. */
const addUsage = (input: number, output: number, cached: number, cost: number) => {
    const day = todayKey();
    if (copilotState.usage.day !== day) {
        copilotState.usage = { day, input: 0, output: 0, cached: 0, calls: 0, cost: 0, budget: copilotState.usage.budget };
    }
    copilotState.usage.input += input;
    copilotState.usage.output += output;
    copilotState.usage.cached += cached;
    copilotState.usage.calls += 1;
    copilotState.usage.cost += cost;
};

export const sendMessage = (text: string) => {
    const content = text.trim();
    if (!content || copilotState.running) return;
    if (compaction) {
        // a compaction is rewriting the transcript: send once it is done
        void compaction.then(() => sendMessage(content));
        return;
    }
    // the attachments belong to this message: snapshot them for the turn and
    // clear the composer for the next one
    pendingRecords = copilotState.attachments.slice();
    copilotState.attachments = [];
    const session = currentSession();
    session.messages.push({
        id: newId("m"),
        role: "user",
        parts: [{ t: "text", text: content }],
        createdAt: Date.now(),
    });
    if (!session.title) session.title = content.slice(0, 48);
    session.updatedAt = Date.now();
    copilotState.urlNotice = "";
    persistSession(session);
    notify();
    void runTurn();
};

export const cancelTurn = () => {
    abort?.abort();
};

/** Answers a pending confirmation: the next request carries the decision. */
export const resumeToolCall = (callId: string, approved: boolean) => {
    if (copilotState.running) return;
    const session = currentSession();
    let pending = false;
    for (const message of session.messages) {
        for (const part of message.parts) {
            if (part.t === "confirm" && part.callId === callId) {
                if (part.decision) return;
                part.decision = approved ? "approved" : "declined";
                pending = true;
            }
            if (part.t === "tool" && part.callId === callId && part.status === "waiting") {
                part.status = "running";
            }
        }
    }
    if (!pending) return;
    notify();
    void runTurn({ [callId]: approved });
};

/** Reverts the view a ui_view call applied and marks its chip undone. */
export const undoView = (callId: string) => {
    const session = currentSession();
    const snapshot = viewUndos.get(callId);
    if (snapshot) {
        useMainStore().copilotRestoreView(snapshot);
        viewUndos.delete(callId);
    }
    for (const message of session.messages) {
        for (const part of message.parts) {
            if (part.t === "view" && part.callId === callId) part.undone = true;
        }
    }
    notify();
};

const viewUndos = new Map<string, CopilotViewSnapshot>();

type CopilotToolPart = Extract<CopilotPart, { t: "tool" }>;

/** A tool call lives in the message that announced it — across resumes too. */
const findToolPart = (callId: string): { message: CopilotMessage; part: CopilotToolPart } | null => {
    for (const message of currentSession().messages) {
        for (const part of message.parts) {
            if (part.t === "tool" && part.callId === callId) return { message, part };
        }
    }
    return null;
};

/** A thinking block ends as soon as anything else arrives. */
const markThinkingDone = (assistant: CopilotMessage) => {
    const last = assistant.parts[assistant.parts.length - 1];
    if (last && last.t === "thinking") last.done = true;
};

const handleEvent = (assistant: CopilotMessage, event: CopilotEvent) => {
    const main = useMainStore();

    if (event.t !== "thinking") {
        markThinkingDone(assistant);
    }

    switch (event.t) {
        case "thinking": {
            const last = assistant.parts[assistant.parts.length - 1];
            if (last && last.t === "thinking" && !last.done) {
                last.text += event.d ?? "";
            } else {
                assistant.parts.push({ t: "thinking", text: event.d ?? "" });
            }
            break;
        }
        case "text": {
            const last = assistant.parts[assistant.parts.length - 1];
            if (last && last.t === "text") {
                last.text += event.d ?? "";
            } else {
                assistant.parts.push({ t: "text", text: event.d ?? "" });
            }
            break;
        }
        case "tool": {
            let part = findToolPart(event.callId)?.part;
            if (!part) {
                part = {
                    t: "tool",
                    callId: event.callId,
                    name: event.name ?? "tool",
                    args: event.args ?? {},
                    status: "running",
                };
                assistant.parts.push(part);
            }
            if (event.name) part.name = event.name;
            if (event.args) part.args = event.args;
            if (event.status) part.status = event.status as CopilotToolStatus;
            if (event.summary !== undefined) part.summary = event.summary;
            if (event.result !== undefined) part.result = event.result;
            if (event.isError !== undefined) part.isError = event.isError;
            if (part.status !== "running" && part.result === undefined) part.result = "";
            break;
        }
        case "widget": {
            const widgetPart: CopilotPart = {
                t: "widget",
                callId: event.callId,
                kind: event.kind,
                props: event.props ?? {},
            };
            // A resumed call's widget belongs under that call, in the message
            // that announced it (the confirm card's message), not in the new row.
            const found = findToolPart(event.callId);
            if (found && found.message !== assistant) {
                const at = found.message.parts.indexOf(found.part);
                found.message.parts.splice(at + 1, 0, widgetPart);
            } else {
                assistant.parts.push(widgetPart);
            }
            break;
        }
        case "view": {
            const props = event.props ?? {};
            assistant.parts.push({ t: "view", callId: event.callId, props });
            const before = main.copilotApplyView(props);
            if (before) viewUndos.set(event.callId, before);
            break;
        }
        case "confirm": {
            const tool = findToolPart(event.callId)?.part;
            if (tool && tool.status === "running") tool.status = "waiting";
            assistant.parts.push({
                t: "confirm",
                callId: event.callId,
                name: event.name,
                args: event.args ?? {},
                title: event.title || `Run ${event.name}?`,
                detail: event.detail ?? "",
            });
            break;
        }
        case "memory": {
            // the agent rewrote the shared memory: the panel shows the new list
            const points = Array.isArray(event.points) ? event.points : [];
            copilotState.memory = {
                ...copilotState.memory,
                points,
                text: points.map((point) => `- ${point}`).join("\n"),
            };
            break;
        }
        case "usage": {
            // one completion's numbers: the turn adds the rounds up, the
            // context is the prompt of the newest call. The part always stays
            // at the end of the message so the line renders under the answer.
            const index = assistant.parts.findIndex((part) => part.t === "usage");
            const existing = index >= 0 ? assistant.parts[index] : undefined;
            const input = event.input ?? 0;
            const output = event.output ?? 0;
            const cached = event.cached ?? 0;
            const context = event.context ?? 0;
            const window = event.window ?? 0;
            const cost = event.cost ?? 0;
            addUsage(input, output, cached, cost);
            const totalCost = (existing?.t === "usage" ? existing.cost ?? 0 : 0) + cost;
            const next: CopilotPart =
                existing && existing.t === "usage"
                    ? {
                          t: "usage",
                          input: existing.input + input,
                          output: existing.output + output,
                          cached: existing.cached + cached,
                          context: context || existing.context,
                          window: window || existing.window,
                          ...(totalCost > 0 ? { cost: totalCost } : {}),
                      }
                    : { t: "usage", input, output, cached, context, window, ...(totalCost > 0 ? { cost: totalCost } : {}) };
            if (index >= 0) assistant.parts.splice(index, 1);
            assistant.parts.push(next);
            break;
        }
        case "error": {
            assistant.parts.push({ t: "error", message: event.message || "The copilot failed." });
            break;
        }
        case "awaiting":
        case "continue":
        case "done":
            break;
    }

    notify();
};

const runTurn = async (approvals?: Record<string, boolean>) => {
    if (copilotState.running) return;
    if (!copilotState.instance) {
        copilotState.notice = copilotState.configError || "No AI instance is configured.";
        notify();
        return;
    }

    const session = currentSession();

    // Answering a confirmation continues the assistant message that holds the
    // pending call: the resumed text belongs under the confirm card, and the
    // transcript still has one assistant message, as the model saw it.
    let assistant: CopilotMessage | undefined;
    if (approvals) {
        for (let index = session.messages.length - 1; index >= 0; index--) {
            const message = session.messages[index];
            if (
                message.role === "assistant" &&
                message.parts.some((part) => part.t === "confirm" && part.callId in approvals)
            ) {
                assistant = message;
                break;
            }
        }
    }
    if (!assistant) {
        assistant = { id: newId("m"), role: "assistant", parts: [], createdAt: Date.now() };
        session.messages.push(assistant);
    }
    copilotState.running = true;
    copilotState.notice = "";
    lastActivityAt = Date.now();
    watchWaiting();
    notify();

    const controller = new AbortController();
    abort = controller;
    const main = useMainStore();

    const current: CopilotMessage = assistant;

    // A long turn is a chain of segments: the server runs one request's worth
    // of model round-trips, answers `continue`, and this loop sends the next
    // request with the transcript it just produced (and the view as it is now),
    // so the agent can keep working for as long as its tool-call budget allows.
    try {
        let approval = approvals;
        let carried = true;
        while (carried && !controller.signal.aborted) {
            carried = false;
            touchActivity();
            const body: CopilotWireRequest = {
                instance: copilotState.instance,
                permission: copilotState.permission,
                messages: toWireMessages(session.messages),
                context: requestContext(),
                ...(approval ? { approvals: approval } : {}),
            };
            approval = undefined;

            await streamCopilotTurn(
                body,
                main.getPassword(),
                (event) => {
                    touchActivity();
                    if (event.t === "continue") {
                        carried = true;
                        markThinkingDone(current);
                        copilotState.progress = `continuing — ${event.calls ?? 0} tool calls so far`;
                        notify();
                        return;
                    }
                    handleEvent(current, event);
                },
                controller.signal
            );
        }
        if (controller.signal.aborted) {
            current.parts.push({ t: "text", text: "Stopped." });
        }
    } catch (error) {
        if (controller.signal.aborted) {
            current.parts.push({ t: "text", text: "Stopped." });
        } else {
            current.parts.push({ t: "error", message: error instanceof Error ? error.message : String(error) });
        }
    } finally {
        stopWaitingWatch();
        copilotState.progress = "";
        if (current.parts.length === 0) {
            session.messages = session.messages.filter((message) => message !== current);
        }
        session.messages = session.messages.slice(-MAX_MESSAGES);
        session.updatedAt = Date.now();
        copilotState.running = false;
        if (abort === controller) abort = null;
        persistSession(session);
        notify();
        if (!controller.signal.aborted) {
            maybeCompact(current);
        }
    }
};
