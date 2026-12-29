<script setup lang="ts">
import { computed, ref } from "vue";
import { copilotState, setFull, setInstance, refreshInstances, setOpen, newSession } from "./state";

const open = ref(false);
const label = computed(() => {
    const instance = copilotState.instances.find((item) => item.name === copilotState.instance);
    return instance ? instance.model : copilotState.instance || "no instance";
});

const pick = (name: string) => {
    setInstance(name);
    open.value = false;
};
</script>

<template>
    <div class="cp-head">
        <div class="cp-title"><span class="cp-spark">✦</span><span class="cp-title-text">Copilot</span></div>
        <div class="cp-head-right">
            <button class="cp-new" title="Start a new session" aria-label="New session" @click="newSession()">＋ New session</button>
            <div class="cp-model-wrap">
                <button class="cp-model" :class="{ on: open }" title="AI instance · configured on the server" @click="open = !open">
                    <span class="cp-dot"></span>{{ label }}<span class="cp-car">▾</span>
                </button>
                <div v-if="open" class="cp-menu cp-menu-right">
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
                        OpenAI-compatible endpoints configured on the server: base URL, model names, API key. The browser
                        only picks.
                        <button class="cp-menu-refresh" @click="refreshInstances()">Reload</button>
                    </div>
                </div>
            </div>
            <button class="cp-icon" title="Full screen" @click="setFull(true)">⤢</button>
            <button class="cp-icon" title="Close" @click="setOpen(false)">×</button>
        </div>
    </div>
</template>
