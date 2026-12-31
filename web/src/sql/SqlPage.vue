<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useSessionStore } from '../stores/session'
import AppButton from '../ui/AppButton.vue'
import AppPager from '../ui/AppPager.vue'
import CodeEditor from '../ui/CodeEditor.vue'
import DataTable from '../ui/DataTable.vue'
import EmptyState from '../ui/EmptyState.vue'
import FormField from '../ui/FormField.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import PageHeader from '../ui/PageHeader.vue'
import SelectInput from '../ui/SelectInput.vue'
import { runStatement, StatementError, warehouses, type Rows } from './statement'

// One statement and its result. The text stays in this tab until it is closed.
const { t, locale } = useI18n()
const session = useSessionStore()
const most = 1000
const size = 100
const key = `datawell.sql.${session.user?.userId ?? ''}`
const text = ref('')
try {
  text.value = sessionStorage.getItem(key) ?? ''
} catch { /* This browser keeps nothing. */ }
watch(text, (now) => {
  try {
    sessionStorage.setItem(key, now)
  } catch { /* It is too long, or nothing may be kept. */ }
})

const places = ref<{ id: string; name: string }[]>([])
const place = ref('')
onMounted(async () => {
  try {
    places.value = await warehouses()
    place.value = places.value[0]!.id
  } catch { /* Running says what is wrong. */ }
})
const options = computed(() => places.value.map((one) => ({ value: one.id, label: one.name })))

const running = ref<AbortController>()
const state = ref<'PENDING' | 'RUNNING'>()
const got = ref<Rows>()
const problem = ref<StatementError>()
const stopped = ref(false)
const start = ref(0)
async function run() {
  if (running.value || !text.value.trim()) return
  const mine = new AbortController()
  running.value = mine
  got.value = problem.value = state.value = undefined
  stopped.value = false
  start.value = 0
  try {
    got.value = await runStatement(text.value, mine.signal, { warehouse: place.value || undefined, limit: most, onState: (now) => (state.value = now) })
  } catch (error) {
    if (mine.signal.aborted) stopped.value = true
    else problem.value = error instanceof StatementError ? error : new StatementError('catalog.noAnswer')
  }
  running.value = undefined
}
const stop = () => running.value?.abort()
onBeforeUnmount(stop)

const shown = computed(() => got.value?.rows.slice(start.value, start.value + size) ?? [])
const number = computed(() => new Intl.NumberFormat(locale.value))
const summary = computed(() => {
  if (running.value) return t(state.value === 'RUNNING' ? 'sql.running' : 'catalog.starting')
  if (stopped.value) return t('sql.stopped')
  if (!got.value) return ''
  if (!got.value.columns.length) return t('sql.done')
  const count = number.value.format(got.value.rows.length)
  return got.value.truncated ? t('sql.first', { count }) : t('sql.rows', { count })
})
</script>

<template>
  <PageHeader :title="t('nav.sql')" />
  <div v-if="options.length > 1" class="mb-4 max-w-md">
    <FormField :label="t('sql.warehouse')"><SelectInput v-model="place" :options="options" /></FormField>
  </div>
  <div class="rounded border border-rule">
    <CodeEditor v-model="text" runs language="SQL" :label="t('sql.statement')" class="[--least:8rem]" @run="run" />
  </div>
  <div class="mt-3 mb-6 flex flex-wrap items-center gap-3">
    <AppButton v-if="running" @click="stop">{{ t('sql.stop') }}</AppButton>
    <AppButton v-else variant="primary" :disabled="!text.trim()" @click="run">{{ t('sql.run') }}</AppButton>
    <p role="status" class="text-muted">{{ summary }}</p>
  </div>
  <LoadingSpinner v-if="running" />
  <EmptyState v-else-if="problem" :title="t(problem.key)" :text="problem.said" />
  <template v-else-if="got?.columns.length">
    <DataTable :label="t('sql.result')" :columns="got.columns" :rows="shown" />
    <AppPager v-model:start="start" :total="got.rows.length" :size="size" />
  </template>
</template>
