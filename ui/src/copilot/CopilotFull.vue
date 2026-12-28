<script setup lang="ts">
import { computed, ref } from "vue";
import { useMainStore } from "../store";
import { clockTime } from "./format";
import CopilotThread from "./CopilotThread.vue";
import CopilotComposer from "./CopilotComposer.vue";
import { copilotState, deleteSession, newSession, refreshInstances, selectSession, setFull, setInstance } from "./state";

const store = useMainStore();
const modelOpen = ref(false);
const session = computed(() => copilotState.sessions.find((item) => item.id === copilotState.currentId));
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
                <button class="cp-newchat" @click="newSession()">＋ New chat</button>
                <div class="cp-slabel">Sessions</div>
                <div
                    v-for="item in copilotState.sessions"
                    :key="item.id"
                    class="cp-thr"
                    :class="{ on: item.id === copilotState.currentId }"
                    @click="selectSession(item.id)"
                >
                    <span class="cp-thr-name">{{ item.title || "New chat" }}</span>
                    <button class="cp-thr-del" title="Delete this session" @click.stop="deleteSession(item.id)">×</button>
                </div>
                <div class="cp-fs-side-foot">Sessions live in this browser.</div>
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
