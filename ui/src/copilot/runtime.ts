import { AuiConfig } from "@assistant-ui/vue";
import type { AppendMessage, ExternalStoreAdapter } from "@assistant-ui/core";
import { AssistantRuntimeImpl, ExternalStoreRuntimeCore } from "@assistant-ui/core/internal";
import { RuntimeAdapter } from "@assistant-ui/core/store";
import {
    cancelTurn,
    copilotState,
    currentMessages,
    newSession,
    onCopilotChange,
    selectSession,
    sendMessage,
    sessionList,
} from "./state";
import type { CopilotMessage } from "./types";

/**
 * The assistant-ui binding: the frame (viewport, messages, parts, composer,
 * thread list) is assistant-ui's, driven from our own transcript through an
 * external store. Nothing here talks to a model — the Go loop does — and the
 * same transcript is what the turn endpoint replays.
 */

const textOf = (message: CopilotMessage): string =>
    message.parts
        .filter((part): part is Extract<(typeof message.parts)[number], { t: "text" }> => part.t === "text")
        .map((part) => part.text)
        .join("");

const toThreadMessage = (message: CopilotMessage) => {
    if (message.role === "user") {
        return {
            id: message.id,
            role: "user" as const,
            content: [{ type: "text" as const, text: textOf(message) }],
            createdAt: new Date(message.createdAt),
        };
    }

    const content: any[] = [];
    for (const part of message.parts) {
        switch (part.t) {
            case "text":
                content.push({ type: "text", text: part.text });
                break;
            case "thinking":
                content.push({
                    type: "data",
                    name: "thinking",
                    data: { text: part.text, done: Boolean(part.done) },
                });
                break;
            case "summary":
                content.push({
                    type: "data",
                    name: "summary",
                    data: { text: part.text, replaced: part.replaced, at: part.at },
                });
                break;
            case "usage":
                content.push({
                    type: "data",
                    name: "usage",
                    data: {
                        input: part.input,
                        output: part.output,
                        cached: part.cached,
                        context: part.context,
                        window: part.window,
                    },
                });
                break;
            case "tool":
                content.push({
                    type: "tool-call",
                    toolCallId: part.callId,
                    toolName: part.name,
                    args: part.args ?? {},
                    argsText: JSON.stringify(part.args ?? {}),
                    artifact: { status: part.status, summary: part.summary ?? "", isError: Boolean(part.isError) },
                    ...(part.result !== undefined ? { result: part.result, isError: Boolean(part.isError) } : {}),
                });
                break;
            case "widget":
                content.push({
                    type: "data",
                    name: "widget",
                    data: { callId: part.callId, kind: part.kind, props: part.props ?? {} },
                });
                break;
            case "view":
                content.push({
                    type: "data",
                    name: "view",
                    data: { callId: part.callId, props: part.props ?? {}, undone: Boolean(part.undone) },
                });
                break;
            case "confirm":
                content.push({
                    type: "data",
                    name: "confirm",
                    data: {
                        callId: part.callId,
                        name: part.name,
                        args: part.args ?? {},
                        title: part.title,
                        detail: part.detail,
                        decision: part.decision,
                    },
                });
                break;
            case "error":
                content.push({ type: "data", name: "error", data: { message: part.message } });
                break;
        }
    }

    return {
        id: message.id,
        role: "assistant" as const,
        content,
        createdAt: new Date(message.createdAt),
    };
};

const makeAdapter = (): ExternalStoreAdapter<CopilotMessage> => ({
    messages: currentMessages(),
    isRunning: copilotState.running,
    convertMessage: (message) => toThreadMessage(message),
    onNew: async (message: AppendMessage) => {
        const text = message.content
            .filter((part): part is Extract<AppendMessage["content"][number], { type: "text" }> => part.type === "text")
            .map((part) => part.text)
            .join("");
        sendMessage(text);
    },
    onCancel: async () => {
        cancelTurn();
    },
    adapters: {
        threadList: {
            threadId: copilotState.currentId,
            threads: sessionList(),
            onSwitchToThread: (threadId: string) => selectSession(threadId),
            onSwitchToNewThread: () => newSession(),
        },
    },
});

export const copilotCore = new ExternalStoreRuntimeCore(makeAdapter());

/** Publishes the current transcript/run state to the runtime. */
export const syncCopilotRuntime = () => {
    copilotCore.setAdapter(makeAdapter());
};

onCopilotChange(syncCopilotRuntime);

export const copilotRuntime = new AssistantRuntimeImpl(copilotCore);

/** The config the AuiProvider takes: one thread runtime, bound to the store's thread list. */
export const copilotAuiConfig = AuiConfig({ threads: RuntimeAdapter(copilotRuntime) });
