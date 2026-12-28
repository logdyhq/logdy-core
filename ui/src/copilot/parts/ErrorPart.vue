<script setup lang="ts">
defineProps<{ message: string }>();
</script>

<template>
    <div class="cp-error">{{ message }}</div>
</template>
