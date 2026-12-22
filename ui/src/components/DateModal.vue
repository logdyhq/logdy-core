<script setup lang="ts">
import moment, { DurationInputArg2 } from 'moment';
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import { useMainStore } from '../store';

const emit = defineEmits<{
    (e: 'close'): void,
    (e: 'change', range: { from: number, to: number }): void
}>()

type Period = "5_m" | "15_m" | "30_m" | "1_h" | "4_h" | "1_d"

const changePeriod = (period?: Period) => {
    if (!period) {
        emit("change", {
            from: 0,
            to: 0
        })
        emit("close")
    } else {
        let splitted = period.split("_")
        from.value = moment().subtract(parseInt(splitted[0]), splitted[1] as DurationInputArg2).format().slice(0, 19)
        to.value = undefined

        // a preset is a finished choice: apply it instead of asking for Submit
        submitDates(true)
    }
}

const from = ref<string | undefined>()
const to = ref<string | undefined>()

// both fields filled the wrong way round: say so instead of applying an empty
// window with the two stamps swapped
const invalidRange = computed(() =>
    !!(from.value && to.value && moment(from.value).valueOf() > moment(to.value).valueOf()))

const onKey = (event: KeyboardEvent) => {
    if (event.key === "Escape") {
        emit("close")
    }
}

onMounted(() => {
    document.addEventListener("keydown", onKey)
    const store = useMainStore()

    if (store.datepicker.from) {
        from.value = moment(store.datepicker.from * 1000).format().slice(0, 19)
    }
    if (store.datepicker.to) {
        to.value = moment(store.datepicker.to * 1000).format().slice(0, 19)
    }
})

onBeforeUnmount(() => {
    document.removeEventListener("keydown", onKey)
})

const setToNow = (r: "from" | "to") => {
    switch (r) {
        case 'from':
            from.value = moment().format().slice(0, 19)
            break
        case 'to':
            to.value = moment().format().slice(0, 19)

    }
}

const submitDates = (close?: boolean) => {
    if (invalidRange.value) {
        return
    }
    // an empty field is an open end: moment(undefined) would turn an empty
    // "pick from" into *now*, collapsing the window (or inverting it) whenever
    // only the end is picked
    emit("change", {
        from: from.value ? moment(from.value).unix() : 0,
        to: to.value ? moment(to.value).unix() : 0
    })
    if (close) {
        emit("close")
    }
}

</script>
<template>
    <div class="modal">
        <div class="date-picker">
            <span class="picker-label">Pick from:</span>
            <div class="picker-row">
                <input type="datetime-local" step="1" class="date-input" v-model="from" />
                <button class="btn-sm" @click="setToNow('from')">Now</button>
            </div>
            <div class="presets">
                <button class="btn-sm" @click="changePeriod('5_m')">Past 5 minutes</button>
                <button class="btn-sm" @click="changePeriod('15_m')">Past 15 minutes</button>
                <button class="btn-sm" @click="changePeriod('30_m')">Past 30 minutes</button>
                <button class="btn-sm" @click="changePeriod('1_h')">Past 1 hour</button>
                <button class="btn-sm" @click="changePeriod('4_h')">Past 4 hours</button>
                <button class="btn-sm" @click="changePeriod('1_d')">Past 1 day</button>
            </div>
            <hr />
            <span class="picker-label">Pick to:</span>
            <div class="picker-row">
                <input type="datetime-local" step="1" class="date-input" v-model="to" />
                <button class="btn-sm" @click="setToNow('to')">Now</button>
            </div>
            <hr />
            <div class="picker-error" v-if="invalidRange">Pick from is after Pick to</div>
            <div class="submit-row">
                <button class="btn-sm" :disabled="invalidRange" @click="submitDates()">Submit</button>
                <button class="btn-sm" :disabled="invalidRange" @click="submitDates(true)">Submit and close</button>
                <button class="btn-sm" @click="changePeriod()">Clear</button>
            </div>
        </div>
    </div>
    <div class="overlay" @click="$emit('close')"></div>
</template>

<style lang="scss" scoped>
// Click-away layer only: the picker is a dropdown anchored under the toolbar
// cluster, not a centred dialog.
.overlay {
    position: fixed;
    inset: 0;
    z-index: 9999;
}

.modal {
    position: absolute;
    top: calc(100% + 10px);
    right: 0;
    display: flex;
    flex-direction: column;
    box-sizing: border-box;
    width: 320px;
    max-height: calc(100vh - 80px);
    overflow-y: auto;
    background: var(--surface);
    border: 1px solid var(--line);
    border-radius: 12px;
    box-shadow: var(--shadow-lg);
    padding: 16px 18px;
    z-index: 10000;
    animation: picker-in .15s cubic-bezier(.2, .8, .3, 1);

    .date-picker {
        display: flex;
        flex-direction: column;
        gap: 8px;
    }

    .picker-label {
        color: var(--text-muted);
        font-size: 12px;
        font-weight: 500;
    }

    .picker-error {
        color: var(--danger);
        font-size: 12px;
    }

    .picker-row {
        display: flex;
        align-items: center;
        gap: 6px;

        .date-input {
            flex: 1;
            min-width: 0;
        }
    }

    .date-input {
        border: 1px solid var(--line);
        border-radius: 8px;
        background: var(--surface);
        color: var(--font);
        padding: 6px 8px;
        font-size: 12px;
        font-family: inherit;

        &:focus {
            outline: none;
            border-color: var(--info-strong);
        }
    }

    .presets {
        display: flex;
        flex-wrap: wrap;
        gap: 6px;
    }

    hr {
        width: 100%;
        margin: 4px 0;
        opacity: .15;
    }

    .submit-row {
        display: flex;
        flex-wrap: wrap;
        gap: 6px;
        margin-top: 2px;
    }

    .btn-sm {
        margin-right: 0;
    }
}

@keyframes picker-in {
    from {
        opacity: 0;
        transform: translateY(-6px);
    }
}
</style>
