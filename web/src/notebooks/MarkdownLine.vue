<script setup lang="ts">
import type { Inline } from './markdown'

defineProps<{ parts: Inline[] }>()
</script>

<template>
  <template v-for="(part, i) in parts" :key="i"><component :is="part.as" v-if="part.as" :class="{ 'rounded bg-tag px-1': part.as === 'code' }">{{ part.text }}</component><template v-else>{{ part.text }}</template></template>
</template>
