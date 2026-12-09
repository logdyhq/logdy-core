<script lang="ts" setup>
import { useMainStore } from '../store';
import Clock from './icon/Clock.vue'
import Close from './icon/Close.vue'
import Pause from './icon/Pause.vue'
import PlayNext from './icon/PlayNext.vue'
import DateModal from '../components/DateModal.vue';
import { ref } from 'vue';
import Cog from './icon/Cog.vue';
import Docker from './icon/Docker.vue';

const store = useMainStore()
const datepickerVisible = ref<boolean>()

const updateDates = (range: { from: number, to: number }) => {
    store.datepicker = { ...range }
    void store.loadPage()
}

const clearTimeframe = () => {
    store.clearTimeframe()
    void store.loadPage()
}

</script>
<template>
    <div style="display:relative; margin-right: 6px;">
        <button @click="datepickerVisible = true" class="timeframe-chip"
            :class="{ active: store.timeframeActive }" :title="store.timeframeActive
                ? 'Showing logs in ' + store.datepickerLabel + ' — click to change'
                : 'All time — click to show only a time range'">
            <Clock />
            <span v-html="store.datepickerLabel"></span>
            <span v-if="store.timeframeActive" class="timeframe-clear" title="Clear the timeframe"
                @click.stop="clearTimeframe">
                <Close />
            </span>
        </button>
        <DateModal v-if="datepickerVisible" @close="datepickerVisible = false" @change="updateDates" />
    </div>
    <div class="ctrls">
        <button v-if="store.initSettings?.dockerEnabled" @click="store.modalShow = 'docker'" class="ctrl-btn"
            v-tooltip="'Pick docker containers to stream their logs'">
            <Docker width="17" height="17" />
        </button>
        <button :disabled="store.receiveStatus.includes('following')" @click="store.changeReceiveStatus('following')"
            class="ctrl-btn" v-tooltip="'Resume incoming messages, starting with the latest (space)'">
            <PlayNext width="19" height="19" />
        </button>
        <button :disabled="store.receiveStatus === 'paused'" @click="store.changeReceiveStatus('paused')"
            class="ctrl-btn" v-tooltip="'Pause incoming messages (space)'">
            <Pause width="19" height="19" />
        </button>

    </div>
    <button @click="store.settingsDrawer = true" style="padding: 5px 8px">
        <Cog />
    </button>
</template>