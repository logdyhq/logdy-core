<script lang="ts" setup>
import { useMainStore } from '../store';
import Clock from './icon/Clock.vue'
import Close from './icon/Close.vue'
import Pause from './icon/Pause.vue'
import PlayNext from './icon/PlayNext.vue'
import DateModal from '../components/DateModal.vue';
import { onMounted, ref } from 'vue';
import Docker from './icon/Docker.vue';
import Sources from './icon/Sources.vue';
import Columns from './icon/Columns.vue';
import { client } from '../api';
import { themeHandler } from '../theme';
import Sun from './icon/Sun.vue';
import Moon from './icon/Moon.vue';

const store = useMainStore()
// the theme is a top-level ref so the template sees the current value
const theme = themeHandler.theme
const datepickerVisible = ref<boolean>()

// The native sources endpoints answer 503 outside `logdy service`, the way the
// docker endpoints do outside `logdy docker`. The docker picker hides behind a
// flag the server sends in the init settings; the sources API has no such flag,
// so the panel probes it once and the button hides on the definitive "not
// enabled" answer. Any other answer (auth pending, old backend) keeps the
// button visible — the panel itself explains what is wrong.
const sourcesAvailable = ref<boolean | undefined>(undefined)

onMounted(async () => {
    const res = await client.sourcesList(store.getPassword())
    if (res.status === 200) {
        sourcesAvailable.value = true
    } else if (res.status === 503) {
        sourcesAvailable.value = false
    }
})

const updateDates = (range: { from: number, to: number }) => {
    store.applyTimeframe(range)
}

// The column picker has its own shortcut: the modal opens on the Columns step
// (for the loaded files) instead of the sources list.
const openColumnPicker = () => {
    store.sourcesOpenColumns = true
    store.modalShow = 'sources'
}

const clearTimeframe = () => {
    store.clearTimeframe()
    void store.loadPage()
}

</script>
<template>
    <div class="ctrls">
        <button @click="datepickerVisible = true" class="ctrl-btn timeframe-chip"
            :class="{ active: store.timeframeActive }" :title="store.timeframeActive
                ? 'Showing logs in ' + store.datepickerLabel + ' — click to change'
                : 'All time — click to show only a time range'">
            <Clock width="15" height="15" />
            <span v-html="store.datepickerLabel"></span>
            <span v-if="store.timeframeActive" class="timeframe-clear" title="Clear the timeframe"
                @click.stop="clearTimeframe">
                <Close width="11" height="11" />
            </span>
        </button>
        <button v-if="store.initSettings?.dockerEnabled" @click="store.modalShow = 'docker'" class="ctrl-btn"
            v-tooltip="'Pick docker containers to stream their logs'">
            <Docker width="17" height="17" />
        </button>
        <button :disabled="store.receiveStatus.includes('following')" @click="store.changeReceiveStatus('following')"
            class="ctrl-btn" v-tooltip="'Resume incoming messages, starting with the latest (space)'">
            <PlayNext width="17" height="17" />
        </button>
        <button :disabled="store.receiveStatus === 'paused'" @click="store.changeReceiveStatus('paused')"
            class="ctrl-btn" v-tooltip="'Pause incoming messages (space)'">
            <Pause width="17" height="17" />
        </button>
        <button v-if="sourcesAvailable !== false" @click="store.modalShow = 'sources'" class="ctrl-btn"
            v-tooltip="'Pick the log sources to read (docker, journald, pm2, nginx, …)'">
            <Sources width="17" height="17" />
        </button>
        <button v-if="sourcesAvailable !== false" @click="openColumnPicker" class="ctrl-btn"
            v-tooltip="'Pick the columns for the loaded logs'">
            <Columns width="17" height="17" />
        </button>
        <button @click="themeHandler.toggleTheme()" class="ctrl-btn theme-toggle"
            :aria-label="theme === 'dark' ? 'Switch to the light theme' : 'Switch to the dark theme'"
            v-tooltip="theme === 'dark' ? 'Switch to the light theme' : 'Switch to the dark theme'">
            <Sun v-if="theme === 'dark'" width="17" height="17" />
            <Moon v-else width="17" height="17" />
        </button>
    </div>
    <DateModal v-if="datepickerVisible" @close="datepickerVisible = false" @change="updateDates" />
</template>
