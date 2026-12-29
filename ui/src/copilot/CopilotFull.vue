<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from "vue";
import { useMainStore } from "../store";
import { clockTime } from "./format";
import CopilotThread from "./CopilotThread.vue";
import CopilotComposer from "./CopilotComposer.vue";
import type { CopilotSession } from "./types";
import {
    archiveSession,
    clearMemory,
    copilotState,
    deleteSession,
    loadMemory,
    newSession,
    refreshInstances,
    renameSession,
    saveMemoryText,
    selectSession,
    setFull,
    setInstance,
    unarchiveSession,
} from "./state";

const store = useMainStore();
const modelOpen = ref(false);
const session = computed(() => copilotState.sessions.find((item) => item.id === copilotState.currentId));
const activeSessions = computed(() => copilotState.sessions.filter((item) => !item.archived));
const archivedSessions = computed(() => copilotState.sessions.filter((item) => item.archived));
const showArchived = ref(false);
const editingId = ref("");
const draft = ref("");

const startRename = (item: CopilotSession) => {
    editingId.value = item.id;
    draft.value = item.title || "";
    void nextTick(() => {
        const input = document.querySelector<HTMLInputElement>(".cp-thr-input");
        input?.focus();
        input?.select();
    });
};
const commitRename = (item: CopilotSession) => {
    if (editingId.value !== item.id) return;
    renameSession(item.id, draft.value);
    editingId.value = "";
};
const cancelRename = () => {
    editingId.value = "";
};

// The shared memory panel: the agent's notes, readable and editable by the
// user (the same list the mode's memory_update tool writes).
const editingMemory = ref(false);
const memoryDraft = ref("");
const memoryError = ref("");

const startMemoryEdit = () => {
    memoryDraft.value = copilotState.memory.text;
    memoryError.value = "";
    editingMemory.value = true;
};
const commitMemory = async () => {
    memoryError.value = await saveMemoryText(memoryDraft.value);
    if (!memoryError.value) editingMemory.value = false;
};
const clearMemoryNow = async () => {
    memoryError.value = await clearMemory();
};

onMounted(() => {
    void loadMemory();
});
const modelLabel = computed(() => {
    const instance = copilotState.instances.find((item) => item.name === copilotState.instance);
    return instance ? `${instance.name} · ${instance.model}` : copilotState.instance || "no instance";
});
const contextChips = computed(() => {
    const chips: string[] = [];
    const from = store.datepicker.from;
    const to = store.datepicker.to;
    chips.push(from || to ? `window ${clockTime(from * 1000)}–${clockTime(to * 1000)}` : "window: all time");
    if (store.searchbar && store.searchbar.trim()) chips.push(`q: ${store.searchbar.trim()}`);
    chips.push(`${store.displayRows.length} rows`);
    return chips;
});
const pick = (name: string) => {
    setInstance(name);
    modelOpen.value = false;
};
</script>

<template>
    <div class="cp-full">
        <div class="cp-fs-top">
            <span class="cp-spark">✦</span>
            <span class="cp-fname">Copilot</span>
            <span class="cp-fsep">/</span>
            <span class="cp-fthread">{{ session?.title || "New chat" }}</span>
            <span class="cp-grow"></span>
            <div class="cp-model-wrap">
                <button class="cp-model" :class="{ on: modelOpen }" title="AI instance · configured on the server" @click="modelOpen = !modelOpen">
                    <span class="cp-dot"></span>{{ modelLabel }}<span class="cp-car">▾</span>
                </button>
                <div v-if="modelOpen" class="cp-menu cp-menu-right">
                    <div class="cp-menu-label">AI instance</div>
                    <button
                        v-for="instance in copilotState.instances"
                        :key="instance.name"
                        class="cp-menu-item"
                        :class="{ on: instance.name === copilotState.instance }"
                        @click="pick(instance.name)"
                    >
                        <span>{{ instance.name }}</span>
                        <span class="cp-menu-sub">{{ instance.model }}</span>
                    </button>
                    <div v-if="copilotState.instances.length === 0" class="cp-menu-empty">
                        {{ copilotState.configError || "No AI instances are configured." }}
                    </div>
                    <div class="cp-menu-foot">
                        OpenAI-compatible endpoints configured on the server.
                        <button class="cp-menu-refresh" @click="refreshInstances()">Reload</button>
                    </div>
                </div>
            </div>
            <button class="cp-btn cp-btn-sm" @click="setFull(false)">Exit full screen</button>
        </div>
        <div class="cp-fs-body">
            <aside class="cp-fs-side">
                <button class="cp-newchat" @click="newSession()">＋ New session</button>
                <div class="cp-slabel">Sessions</div>
                <div
                    v-for="item in activeSessions"
                    :key="item.id"
                    class="cp-thr"
                    :class="{ on: item.id === copilotState.currentId }"
                    @click="selectSession(item.id)"
                >
                    <input
                        v-if="editingId === item.id"
                        v-model="draft"
                        class="cp-thr-input"
                        maxlength="80"
                        aria-label="Session title"
                        @click.stop
                        @keydown.enter.prevent="commitRename(item)"
                        @keydown.esc.prevent="cancelRename()"
                        @blur="commitRename(item)"
                    />
                    <span v-else class="cp-thr-name" title="Double-click to rename" @dblclick.stop="startRename(item)">
                        {{ item.title || "New chat" }}
                    </span>
                    <button class="cp-thr-act" title="Rename this session" aria-label="Rename this session" @click.stop="startRename(item)">
                        ✎
                    </button>
                    <button class="cp-thr-act" title="Archive this session" aria-label="Archive this session" @click.stop="archiveSession(item.id)">
                        ▣
                    </button>
                    <button class="cp-thr-del" title="Delete this session" aria-label="Delete this session" @click.stop="deleteSession(item.id)">×</button>
                </div>
                <button v-if="archivedSessions.length" class="cp-arch-toggle" @click="showArchived = !showArchived">
                    Archived ({{ archivedSessions.length }}) {{ showArchived ? "▴" : "▾" }}
                </button>
                <template v-if="showArchived">
                    <div
                        v-for="item in archivedSessions"
                        :key="item.id"
                        class="cp-thr cp-thr-archived"
                        :class="{ on: item.id === copilotState.currentId }"
                        @click="selectSession(item.id)"
                    >
                        <span class="cp-thr-name">{{ item.title || "New chat" }}</span>
                        <button
                            class="cp-thr-act"
                            title="Unarchive this session"
                            aria-label="Unarchive this session"
                            @click.stop="unarchiveSession(item.id)"
                        >
                            ↺
                        </button>
                        <button class="cp-thr-del" title="Delete this session" aria-label="Delete this session" @click.stop="deleteSession(item.id)">×</button>
                    </div>
                </template>
                <div class="cp-memory">
                    <div class="cp-slabel">
                        Memory
                        <span v-if="copilotState.memory.enabled" class="cp-memory-count">
                            {{ copilotState.memory.points.length }} / {{ copilotState.memory.maxPoints }}
                        </span>
                    </div>
                    <template v-if="copilotState.memory.enabled">
                        <textarea
                            v-if="editingMemory"
                            v-model="memoryDraft"
                            class="cp-memory-input"
                            rows="6"
                            spellcheck="false"
                            aria-label="Memory notes"
                        ></textarea>
                        <p v-else class="cp-memory-text">
                            {{ copilotState.memory.text || "Nothing saved yet — the assistant keeps durable notes here across conversations." }}
                        </p>
                        <div v-if="memoryError" class="cp-memory-error">{{ memoryError }}</div>
                        <div class="cp-memory-actions">
                            <template v-if="editingMemory">
                                <button class="cp-btn cp-btn-sm" @click="commitMemory()">Save</button>
                                <button class="cp-btn cp-btn-sm" @click="editingMemory = false">Cancel</button>
                            </template>
                            <template v-else>
                                <button class="cp-btn cp-btn-sm" @click="startMemoryEdit()">Edit</button>
                                <button v-if="copilotState.memory.points.length" class="cp-btn cp-btn-sm" @click="clearMemoryNow()">Clear</button>
                            </template>
                        </div>
                    </template>
                    <p v-else class="cp-memory-text">Memory is disabled on this server (--ai-memory=false).</p>
                </div>
                <div class="cp-fs-side-foot">
                    {{
                        copilotState.sessionsEnabled
                            ? "Conversations are kept on the server."
                            : "Server storage is off (--ai-sessions=false) — conversations live in this tab only."
                    }}
                </div>
            </aside>
            <div class="cp-fs-main">
                <div class="cp-fs-context">
                    <span class="cp-fs-context-label">Context</span>
                    <span v-for="chip in contextChips" :key="chip" class="cp-ctx"><span class="cp-ctxt">{{ chip }}</span></span>
                </div>
                <CopilotThread />
                <CopilotComposer />
            </div>
        </div>
    </div>
</template>
