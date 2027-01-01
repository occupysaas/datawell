<script setup lang="ts">
import { computed, h, type VNode } from 'vue'
import { useI18n } from 'vue-i18n'
import { clean, type Part } from './html'

// Formatted output, built anew from what html.ts let through.
const props = defineProps<{ html: string; label: string }>()
const { t } = useI18n()
const cleaned = computed(() => clean(props.html))
const build = (parts: Part[]): (VNode | string)[] => parts.map((part) => (part.as ? h(part.as, { colspan: part.across, rowspan: part.down }, build(part.parts ?? [])) : part.text ?? ''))
const Parts = () => build(cleaned.value.parts)
</script>

<template>
  <div v-if="cleaned.parts.length" role="region" tabindex="0" :aria-label="label" dir="auto" class="output-html max-h-[40rem] overflow-auto rounded border border-hair bg-bg p-3 text-sm"><Parts /></div>
  <p v-if="cleaned.left.length" class="text-sm text-muted">{{ t('notebooks.leftOut', { kinds: cleaned.left.join(', ') }) }}</p>
</template>

<style>
.output-html :is(h3, h4, h5, h6) { font-weight: bold; margin-block: 0.5rem; }
.output-html :is(p, ul, ol, dl, pre, blockquote, table) { margin-block: 0.5rem; }
.output-html ul { list-style: disc; padding-inline-start: 1.5rem; }
.output-html ol { list-style: decimal; padding-inline-start: 1.5rem; }
.output-html :is(dd, blockquote) { padding-inline-start: 1.5rem; }
.output-html :is(th, td) { border: 1px solid var(--hair); padding: 0.25rem 0.5rem; text-align: start; vertical-align: top; }
.output-html th { font-weight: bold; }
</style>
