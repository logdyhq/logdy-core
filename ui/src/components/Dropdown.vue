<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'

/**
 * A small styled dropdown: a trigger chip plus a teleported menu, so a short
 * container (the timeline chart) cannot clip the list. Menu chrome matches the
 * modal/toolbar language: hairline border, rounded card, soft shadow.
 */
const props = defineProps<{
    modelValue: string
    options: { value: string, label: string }[]
    title?: string
}>()

const emit = defineEmits<{
    (e: 'update:modelValue', value: string): void
}>()

const open = ref(false)
const root = ref<HTMLElement | null>(null)
const menu = ref<HTMLElement | null>(null)
const pos = ref({ top: 0, left: 0 })

const selected = computed(() =>
    props.options.find(option => option.value === props.modelValue)?.label ?? props.options[0]?.label ?? "")

const place = () => {
    const trigger = root.value?.getBoundingClientRect()
    if (!trigger) {
        return
    }
    // keep the menu on screen even near the right edge
    const width = menu.value?.offsetWidth ?? 170
    pos.value = {
        top: trigger.bottom + 6,
        left: Math.max(8, Math.min(trigger.left, window.innerWidth - width - 8)),
    }
}

const toggle = () => {
    open.value = !open.value
    if (open.value) {
        requestAnimationFrame(place)
    }
}

const pick = (value: string) => {
    open.value = false
    if (value !== props.modelValue) {
        emit('update:modelValue', value)
    }
}

const onDocClick = (event: MouseEvent) => {
    const target = event.target as Node
    if (root.value?.contains(target) || menu.value?.contains(target)) {
        return
    }
    open.value = false
}

const onKey = (event: KeyboardEvent) => {
    if (event.key === 'Escape') {
        open.value = false
    }
}

onMounted(() => {
    document.addEventListener('click', onDocClick)
    document.addEventListener('keydown', onKey)
})

onBeforeUnmount(() => {
    document.removeEventListener('click', onDocClick)
    document.removeEventListener('keydown', onKey)
})
</script>

<template>
    <div class="dropdown" ref="root">
        <button class="dropdown-trigger" :class="{ open }" :title="title" @click="toggle">
            <span>{{ selected }}</span>
            <svg width="8" height="5" viewBox="0 0 8 5" fill="none" aria-hidden="true">
                <path d="M1 1l3 3 3-3" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
            </svg>
        </button>
    </div>
    <Teleport to="body">
        <div v-if="open" class="dropdown-menu" ref="menu" :style="{ top: pos.top + 'px', left: pos.left + 'px' }">
            <button v-for="option in options" :key="option.value" class="dropdown-item"
                :class="{ selected: option.value === modelValue }" @click="pick(option.value)">
                <span>{{ option.label }}</span>
                <svg class="check" width="11" height="9" viewBox="0 0 11 9" fill="none" aria-hidden="true">
                    <path d="M1 4.5L4 7.5L10 1.5" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"
                        stroke-linejoin="round" />
                </svg>
            </button>
        </div>
    </Teleport>
</template>

<style lang="scss" scoped>
.dropdown {
    position: relative;
    display: inline-flex;
}

.dropdown-trigger {
    display: flex;
    align-items: center;
    gap: 5px;
    height: 22px;
    padding: 0 8px;
    border: 1px solid var(--hl-bg3);
    border-radius: 6px;
    background: var(--bg-btn);
    color: var(--text-muted, #cdd1d6);
    font-size: 11px;
    font-weight: 500;
    white-space: nowrap;
    cursor: pointer;

    &:hover,
    &.open {
        background: var(--hl-bg2);
        color: var(--font);
    }

    svg {
        opacity: .7;
    }
}

// Teleported to the body: the chart clips its own overflow, and a menu may not
// be clipped by the container it was triggered from.
.dropdown-menu {
    position: fixed;
    z-index: 10050;
    box-sizing: border-box;
    min-width: 170px;
    max-height: 320px;
    overflow-y: auto;
    display: flex;
    flex-direction: column;
    gap: 2px;
    padding: 5px;
    background: var(--hl-bg);
    border: 1px solid var(--hl-bg3);
    border-radius: 10px;
    box-shadow: 0 12px 32px rgba(0, 0, 0, .35), 0 2px 8px rgba(0, 0, 0, .2);
    animation: menu-in .12s ease-out;
}

.dropdown-item {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 6px 10px;
    border: none;
    border-radius: 6px;
    background: transparent;
    color: var(--font);
    font-size: 12px;
    text-align: left;
    cursor: pointer;

    .check {
        opacity: 0;
        color: var(--info, #4c9aff);
        flex: 0 0 auto;
    }

    &:hover {
        background: var(--hl-bg2);
    }

    &.selected {
        background: color-mix(in srgb, var(--info, #4c9aff) 16%, transparent);

        .check {
            opacity: 1;
        }
    }
}

@keyframes menu-in {
    from {
        opacity: 0;
        transform: translateY(-4px);
    }
}
</style>
