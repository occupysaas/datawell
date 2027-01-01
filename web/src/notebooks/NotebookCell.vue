<script setup lang="ts">
import { computed, nextTick, ref, useTemplateRef } from 'vue'
import { useI18n } from 'vue-i18n'
import AppButton from '../ui/AppButton.vue'
import ChoiceMenu from '../ui/ChoiceMenu.vue'
import CodeEditor from '../ui/CodeEditor.vue'
import MarkdownText from './MarkdownText.vue'
import { languageOf, outputs, type Cell, type Language } from './notebook'
import RunResult from './RunResult.vue'
import type { Result } from './running'

const props = defineProps<{ cell: Cell; language: Language; number: number; last: boolean; readonly: boolean; runs: boolean; waits: boolean; result?: Result }>()
const emit = defineEmits<{ change: [text: string]; move: [by: -1 | 1]; remove: []; run: [] }>()
const { t } = useI18n()
const editor = useTemplateRef('editor')
const kind = computed(() => languageOf(props.cell, props.language))
const names = { PYTHON: 'Python', SQL: 'SQL', SCALA: 'Scala', R: 'R', SHELL: 'Shell', OTHER: '' }
const name = computed(() => (kind.value === 'MARKDOWN' ? t('notebooks.text') : names[kind.value]))
const label = computed(() => t('notebooks.cell', { number: props.number }) + (name.value && ` · ${name.value}`))
// Text is shown as it reads. An empty one has nothing to show yet.
const writing = ref(kind.value === 'MARKDOWN' && !props.cell.text && !props.readonly)
const results = computed(() => outputs(props.cell))
const actions = computed(() => [
  ...(props.number > 1 ? [{ value: 'up', label: t('notebooks.moveUp') }] : []),
  ...(props.last ? [] : [{ value: 'down', label: t('notebooks.moveDown') }]),
  { value: 'remove', label: t('notebooks.deleteCell') },
])
function act(choice: string) {
  if (choice === 'remove') emit('remove')
  else emit('move', choice === 'up' ? -1 : 1)
}
// Typing %md turns code into text. The editor stays until its writer is done.
function change(text: string) {
  writing.value = true
  emit('change', text)
}
async function write() {
  writing.value = !writing.value
  await nextTick()
  editor.value?.focus()
}
</script>

<template>
  <li class="rounded border border-hair">
    <div class="flex min-h-11 items-center gap-2 border-b border-hair ps-3">
      <p class="grow text-sm text-muted">{{ label }}</p>
      <AppButton v-if="runs && kind !== 'MARKDOWN'" variant="tab" :busy="waits || result?.run.state === 'RUNNING'" :aria-label="`${t('sql.run')}: ${label}`" @click="emit('run')">{{ t('sql.run') }}</AppButton>
      <template v-if="!readonly">
        <AppButton v-if="kind === 'MARKDOWN'" variant="tab" :aria-pressed="writing" :aria-label="`${t('notebooks.edit')}: ${label}`" @click="write">{{ t('notebooks.edit') }}</AppButton>
        <ChoiceMenu icon="more" :label="t('notebooks.cellActions', { number })" :options="actions" @choose="act" />
      </template>
    </div>
    <div v-if="kind === 'MARKDOWN' && !writing" class="p-3"><MarkdownText :text="cell.text" /></div>
    <CodeEditor v-else ref="editor" :model-value="cell.text" :label="label" :language="kind" :readonly="readonly" :runs="runs && kind !== 'MARKDOWN'" @update:model-value="change" @run="emit('run')" />
    <RunResult v-if="result && kind !== 'MARKDOWN'" :result="result" :number="number" :changed="result.run.text !== cell.text" />
    <div v-else-if="results.length" role="group" :aria-label="t('notebooks.output', { number })" class="grid gap-2 border-t border-hair bg-tag p-3">
      <template v-for="(result, i) in results" :key="i">
        <p v-if="result.hidden" class="text-sm text-muted">{{ t('notebooks.outputHidden', { kind: result.text }) }}</p>
        <!-- Wide tables scroll, also with the keyboard. -->
        <pre v-else dir="ltr" tabindex="0" :aria-label="t('notebooks.output', { number })" role="region" :class="{ 'text-accent': result.failed }" class="overflow-x-auto text-sm">{{ result.text }}</pre>
      </template>
    </div>
  </li>
</template>
