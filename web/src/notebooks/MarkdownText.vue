<script setup lang="ts">
import { computed } from 'vue'
import { readMarkdown } from './markdown'
import MarkdownLine from './MarkdownLine.vue'

const props = defineProps<{ text: string }>()
const blocks = computed(() => readMarkdown(props.text))
const looks = { h3: 'text-2xl font-bold', h4: 'text-xl font-bold', h5: 'text-lg font-bold', p: '', ul: 'list-disc ps-6', ol: 'list-decimal ps-6' }
</script>

<template>
  <div dir="auto" class="grid gap-2 wrap-anywhere">
    <template v-for="(block, i) in blocks" :key="i">
      <pre v-if="block.as === 'pre'" dir="ltr" class="rounded bg-tag p-3 text-sm whitespace-pre-wrap">{{ block.text }}</pre>
      <component :is="block.as" v-else :class="looks[block.as]">
        <template v-if="'items' in block"><li v-for="(item, j) in block.items" :key="j"><MarkdownLine :parts="item" /></li></template>
        <MarkdownLine v-else :parts="block.parts" />
      </component>
    </template>
  </div>
</template>
