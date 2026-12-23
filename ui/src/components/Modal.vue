<script setup lang="ts">
import { onBeforeUnmount, onMounted } from "vue"

const emit = defineEmits<{
    (e: 'close'): void,
}>()
// a few modals (the sources picker) need the room of the wider split-pane
// layout the design settled on; the rest stay at the default width
defineProps<{
    wide?: boolean,
}>()

// Escape closes the dialog the way its Close does: a full-screen modal that
// only closes from one corner's button feels stuck.
const onKeydown = (event: KeyboardEvent) => {
    if (event.key === "Escape") {
        emit("close")
    }
}

onMounted(() => document.addEventListener("keydown", onKeydown))
onBeforeUnmount(() => document.removeEventListener("keydown", onKeydown))
</script>

<template>
    <div class="modal" :class="{ wide }">
        <div class="close">
            <button @click="$emit('close')">Close</button>
        </div>
        <slot></slot>
    </div>
    <div class="overlay"></div>
</template>

<style lang="scss" scoped>
.overlay {
    position: fixed;
    inset: 0;
    background: rgba(20, 22, 26, 0.35);
    backdrop-filter: blur(6px);
    -webkit-backdrop-filter: blur(6px);
    z-index: 9999;
    animation: overlay-in .15s ease-out;
}

.modal {
    position: fixed;
    // centred with gutters on every side: max-height must include the padding
    // (border-box), or the card sticks past the bottom edge of the screen
    top: 50%;
    left: 50%;
    transform: translate(-50%, -50%);
    box-sizing: border-box;
    display: flex;
    flex-direction: column;
    width: min(920px, calc(100vw - 40px));
    max-height: calc(100vh - 48px);
    overflow-y: auto;
    background: var(--surface);
    border: 1px solid var(--line);
    border-radius: 14px;
    box-shadow: var(--shadow-lg);
    padding: 26px 28px;
    z-index: 10000;
    animation: modal-in .18s cubic-bezier(.2, .8, .3, 1);

    // the split-pane picker wants the room: fill the viewport, leaving 100px
    // gutters on every side
    &.wide {
        width: calc(100vw - 200px);
        height: calc(100vh - 200px);
        max-height: calc(100vh - 200px);
    }

    .close {
        position: absolute;
        top: 16px;
        right: 16px;

        button {
            padding: 4px 12px;
            border: 1px solid transparent;
            border-radius: 8px;
            background: transparent;
            color: var(--text-muted, #bbb);
            font-size: 12px;
            font-weight: 500;

            &:hover {
                background: var(--hl-bg);
                color: var(--font);
                border-color: transparent;
            }
        }
    }

    // Shared content rhythm for every modal: heading, hint line, the action
    // toolbar and form fields each component puts in its slot.
    :deep(h2) {
        margin: 0 0 4px;
        font-size: 17px;
        font-weight: 650;
        letter-spacing: -0.01em;
    }

    :deep(.hint) {
        margin: 0 0 14px;
        color: var(--text-muted);
        font-size: 13px;
        line-height: 1.5;
    }

    :deep(.toolbar) {
        display: flex;
        align-items: center;
        gap: 8px;
        margin-bottom: 16px;
    }

    :deep(input[type="text"]),
    :deep(input[type="password"]),
    :deep(input[type="number"]) {
        border: 1px solid var(--line);
        border-radius: 8px;
        background: var(--surface);
        color: var(--font);
        padding: 6px 10px;
        font-size: 13px;

        &:focus {
            outline: none;
            border-color: var(--info-strong);
        }
    }
}

@keyframes modal-in {
    from {
        opacity: 0;
        transform: translate(-50%, calc(-50% + 12px)) scale(.985);
    }
}

@keyframes overlay-in {
    from {
        opacity: 0;
    }
}
</style>
