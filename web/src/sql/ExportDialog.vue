<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import { fileName, toCsv } from './csv'
import { runStatement, StatementError, type Rows } from './statement'

// Takes a result along as a file. If the page has all of it, the file has exactly that.
// Otherwise the query runs again, for more rows. Only a query can have so many rows: a
// statement that changes a table answers with a row or none, so it never runs twice.
const props = defineProps<{ shown: Rows; ran: { text: string; warehouse: string }; name: string }>()
const open = defineModel<boolean>('open', { required: true })
const { t, locale } = useI18n()
const most = 100_000
const bytes = 25 * 1024 * 1024
const number = computed(() => new Intl.NumberFormat(locale.value))
const running = ref<AbortController>()
const problem = ref<StatementError>()
const done = ref<{ count: number; more: boolean }>()
onBeforeUnmount(() => running.value?.abort())

function download({ columns, rows, truncated }: Rows) {
  const url = URL.createObjectURL(new Blob([toCsv(columns, rows)], { type: 'text/csv;charset=utf-8' }))
  const link = document.createElement('a')
  link.href = url
  link.download = fileName(props.name)
  link.click()
  // Some browsers start only after this has ended.
  setTimeout(() => URL.revokeObjectURL(url), 60_000)
  done.value = { count: rows.length, more: truncated }
}
async function save() {
  if (running.value) return
  problem.value = done.value = undefined
  if (!props.shown.truncated) return download(props.shown)
  const mine = new AbortController()
  running.value = mine
  try {
    const all = await runStatement(props.ran.text, mine.signal, { warehouse: props.ran.warehouse || undefined, limit: most, bytes })
    if (!mine.signal.aborted) download(all)
  } catch (error) {
    if (!mine.signal.aborted) problem.value = error instanceof StatementError ? error : new StatementError('catalog.noAnswer')
  }
  running.value = undefined
}
</script>

<template>
  <AppDialog v-model:open="open" :title="t('export.title')">
    <p class="mb-3">{{ shown.truncated ? t('export.again', { shown: number.format(shown.rows.length), most: number.format(most) }) : t('export.all', { count: number.format(shown.rows.length) }) }}</p>
    <p class="text-muted">{{ t('export.formulas') }}</p>
    <p role="status" class="mt-3 font-bold">{{ running ? t('sql.running') : done ? t(done.more ? 'export.first' : 'export.done', { count: number.format(done.count) }) : '' }}</p>
    <div role="alert"><template v-if="problem">
      <p class="font-bold text-accent">{{ t(problem.key) }}</p>
      <p v-if="problem.said" dir="auto" class="wrap-anywhere">{{ problem.said }}</p>
    </template></div>
    <template #footer="{ close }">
      <AppButton v-if="running" @click="running.abort()">{{ t('sql.stop') }}</AppButton>
      <AppButton v-else @click="close">{{ t(done ? 'action.close' : 'action.cancel') }}</AppButton>
      <AppButton variant="primary" :busy="!!running" @click="save">{{ t('export.download') }}</AppButton>
    </template>
  </AppDialog>
</template>
