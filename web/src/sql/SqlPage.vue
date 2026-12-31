<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { api, compatible, type Schemas } from '../api/client'
import { catchFocus } from '../app/focus'
import { useUnsaved } from '../app/unsaved'
import { useSessionStore } from '../stores/session'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import AppPager from '../ui/AppPager.vue'
import ChoiceMenu from '../ui/ChoiceMenu.vue'
import CodeEditor from '../ui/CodeEditor.vue'
import DataTable from '../ui/DataTable.vue'
import EmptyState from '../ui/EmptyState.vue'
import FormField from '../ui/FormField.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import PageHeader from '../ui/PageHeader.vue'
import SelectInput from '../ui/SelectInput.vue'
import TabList from '../ui/TabList.vue'
import TabPanel from '../ui/TabPanel.vue'
import { useTabs } from '../ui/tabs'
import ExportDialog from './ExportDialog.vue'
import type { Chart } from './chart'
import { catalogNames } from './complete'
import QueriesDialog from './QueriesDialog.vue'
import QueryDialog from './QueryDialog.vue'
import ResultChart from './ResultChart.vue'
import ShareDialog from './ShareDialog.vue'
import { runStatement, StatementError, warehouses, type Rows } from './statement'

// One statement and its result. A saved query has its ID in the address. The text of one
// that isn't saved stays in this tab until it is closed.
type Saved = Schemas['SavedQuery']
const { t, locale } = useI18n()
const route = useRoute()
const router = useRouter()
const session = useSessionStore()
const most = 1000
const size = 100
const asked = computed(() => (typeof route.params.id === 'string' ? route.params.id : ''))
const key = `datawell.sql.${session.user?.userId ?? ''}`
function draft() {
  try {
    return sessionStorage.getItem(key) ?? ''
  } catch {
    return '' // This browser keeps nothing.
  }
}
const text = ref(asked.value ? '' : draft())
watch(text, (now) => {
  if (asked.value) return
  try {
    sessionStorage.setItem(key, now)
  } catch { /* It is too long, or nothing may be kept. */ }
})

const opened = ref<Saved>()
const missing = ref<'missing' | 'failed' | 'refused'>()
/** Names to suggest while someone writes. */
const names = catalogNames()
// Someone else can have signed in from another tab meanwhile.
onMounted(() => window.addEventListener('focus', names.forget))
onBeforeUnmount(() => {
  window.removeEventListener('focus', names.forget)
  names.forget()
})

const places = ref<{ id: string; name: string }[]>([])
const place = ref('')
/** The warehouse that was chosen when the query was opened or saved. */
let first = ''
function choosePlace() {
  const usable = (id?: string) => places.value.find((one) => one.id === id)?.id
  first = place.value = usable(opened.value?.warehouseId) ?? usable(place.value) ?? places.value[0]?.id ?? ''
}
onMounted(async () => {
  try {
    places.value = await warehouses()
    choosePlace()
  } catch { /* Running says what is wrong. */ }
})
const options = computed(() => places.value.map((one) => ({ value: one.id, label: one.name })))

const running = ref<AbortController>()
const state = ref<'PENDING' | 'RUNNING'>()
const got = ref<Rows>()
/** What gave the rows on the page. The text may be another one by now. */
const ran = ref({ text: '', warehouse: '' })
const exporting = ref(false)
const chart = ref<Chart>()
const tab = ref('')
useTabs(() => [{ key: 'table', label: t('sql.table') }, { key: 'chart', label: t('chart.title') }], tab)
const problem = ref<StatementError>()
const stopped = ref(false)
const start = ref(0)
async function run() {
  if (running.value || !text.value.trim() || opened.value?.hasParameters) return
  const mine = new AbortController()
  running.value = mine
  got.value = problem.value = state.value = undefined
  stopped.value = false
  start.value = 0
  ran.value = { text: text.value, warehouse: place.value }
  try {
    const rows = await runStatement(ran.value.text, mine.signal, { warehouse: ran.value.warehouse || undefined, limit: most, onState: (now) => { if (running.value === mine) state.value = now } })
    // The last answer can arrive after someone stopped it, or opened another query.
    mine.signal.throwIfAborted()
    got.value = rows
  } catch (error) {
    if (running.value !== mine) return
    if (mine.signal.aborted) stopped.value = true
    else problem.value = error instanceof StatementError ? error : new StatementError('catalog.noAnswer')
  }
  running.value = undefined
  names.forget() // It may have made or deleted a table.
}
const stop = () => running.value?.abort()
onBeforeUnmount(stop)

const mayEdit = computed(() => !opened.value?.trashedAt && (opened.value?.level === 'CAN_EDIT' || opened.value?.level === 'CAN_MANAGE'))
const mayManage = computed(() => !opened.value?.trashedAt && opened.value?.level === 'CAN_MANAGE')
/** Two charts, whatever order their fields are in. */
const same = (a?: Chart, b?: Chart) => a?.kind === b?.kind && a?.x === b?.x && a?.y.join('\0') === b?.y.join('\0')
const dirty = computed(() => !!opened.value && (text.value !== opened.value.text || place.value !== first || !same(chart.value, opened.value.chart)))
useUnsaved(() => dirty.value)
const saving = ref(false)
const status = ref<'saved' | 'conflict' | 'refused' | 'failed'>()
const problems = { conflict: 'sql.conflict', refused: 'notebooks.refused', failed: 'error.save' }
watch(text, () => { if (status.value === 'saved') status.value = undefined })

let latest = 0
async function load() {
  const mine = ++latest
  const id = asked.value
  opened.value = missing.value = status.value = undefined
  if (!id) return
  try {
    const { data, response } = await api.GET('/datawell/1/query/{queryId}', { params: { path: { queryId: id } } })
    if (mine !== latest) return
    if (data) {
      opened.value = data
      text.value = data.text
      chart.value = data.chart
      tab.value = data.chart ? 'chart' : 'table'
      choosePlace()
    } else missing.value = response.status === 404 ? 'missing' : response.status === 403 ? 'refused' : 'failed'
  } catch {
    if (mine === latest) missing.value = 'failed'
  }
}
onMounted(load)
watch(asked, (id) => {
  // A small dialog is about the query that was left.
  naming.value = sharing.value = deleting.value = exporting.value = false
  if (id && opened.value?.id === id) return // It was just saved, and its result stays.
  stop()
  running.value = undefined // Whatever it still answers isn't for this query.
  got.value = problem.value = undefined
  stopped.value = false
  text.value = id ? '' : draft()
  chart.value = undefined
  tab.value = 'table'
  void load()
})

async function save() {
  const query = opened.value
  if (!query) return begin('new')
  if (saving.value || !mayEdit.value) return
  saving.value = true
  status.value = undefined
  const [sent, chosen, drawn] = [text.value, place.value, chart.value]
  try {
    const { data, response } = await api.PUT('/datawell/1/query/{queryId}', {
      params: { path: { queryId: query.id } },
      body: { name: query.name, description: query.description, text: sent, warehouseId: chosen === first ? query.warehouseId : chosen, version: query.version, chart: drawn },
    })
    if (opened.value?.id === query.id) {
      if (data) {
        opened.value = data
        first = chosen
      }
      status.value = data ? 'saved' : response.status === 409 ? 'conflict' : response.status === 403 || response.status === 404 ? 'refused' : 'failed'
    }
  } catch {
    if (opened.value?.id === query.id) status.value = 'failed'
  }
  saving.value = false
}

// The small dialogs. Each use counts, so that a form starts empty.
const listing = ref(false)
const naming = ref(false)
const sharing = ref(false)
const deleting = ref(false)
const copying = ref(false)
const form = ref(0)
/** The query that is being deleted. Another one can be open by now. */
const removing = ref('')
const removeFailed = ref(false)
type Task = 'new' | 'copy' | 'details' | 'share' | 'delete'
const menu = computed(() => ([
  ...(mayEdit.value ? [{ value: 'details', label: t('sql.details') }] : []),
  { value: 'copy', label: t('sql.copy') },
  ...(mayManage.value ? [{ value: 'share', label: t('share.title') }, { value: 'delete', label: t('action.delete') }] : []),
]))
function begin(task: string) {
  form.value++
  removeFailed.value = false
  copying.value = (task as Task) === 'copy'
  if (task === 'share') sharing.value = true
  else if (task === 'delete') deleting.value = true
  else naming.value = true
}
async function named(query: Saved) {
  naming.value = false
  const fresh = query.id !== opened.value?.id
  opened.value = query
  if (!fresh) return void (status.value = undefined)
  first = place.value
  if (!asked.value) {
    try {
      sessionStorage.removeItem(key)
    } catch { /* Nothing was kept. */ }
  }
  await router.push(`/sql/${query.id}`)
  status.value = 'saved'
}
/** What is being written stays. If someone changed the query meanwhile, saving says so. */
function restored(id: string) {
  if (opened.value?.id === id) opened.value = { ...opened.value, trashedAt: undefined }
}
async function remove() {
  const query = opened.value
  if (!query || removing.value === query.id) return
  removing.value = query.id
  removeFailed.value = false
  try {
    const { response } = await compatible.DELETE('/api/2.0/sql/queries/{id}', { params: { path: { id: query.id } } })
    // 404: someone else deleted it, which is just as good.
    if (opened.value?.id !== query.id) { /* Another one is open by now. */ }
    else if ((response.ok || response.status === 404) && dirty.value) {
      // Someone went on writing meanwhile. The text stays, and can be saved as a copy.
      deleting.value = false
      opened.value = { ...opened.value!, trashedAt: new Date().toISOString() }
    } else if (response.ok || response.status === 404) {
      deleting.value = false
      opened.value = undefined // so that nothing is unsaved any more
      await router.push('/sql')
      void catchFocus(() => document.querySelector<HTMLElement>('main h1'))
    } else removeFailed.value = true
  } catch {
    removeFailed.value = opened.value?.id === query.id
  }
  if (removing.value === query.id) removing.value = ''
}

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
  <PageHeader :title="opened?.name ?? t('nav.sql')" :plain="!!opened">
    <AppButton @click="listing = true">{{ t('sql.saved') }}</AppButton>
    <AppButton v-if="asked" @click="router.push('/sql')">{{ t('sql.new') }}</AppButton>
    <ChoiceMenu v-if="opened" icon="more" :label="t('notebooks.actions', { name: opened.name })" :options="menu" @choose="begin" />
  </PageHeader>
  <EmptyState v-if="missing === 'missing'" :title="t('notebooks.missing')" :text="t('notebooks.missingText')" />
  <EmptyState v-else-if="missing" :title="t(missing === 'refused' ? 'catalog.noSql' : 'error.title')" :text="missing === 'refused' ? undefined : t('error.text')"><AppButton @click="load">{{ t('error.retry') }}</AppButton></EmptyState>
  <LoadingSpinner v-else-if="asked && !opened" />
  <template v-else>
    <div v-if="opened" class="mb-4 grid max-w-prose gap-1 wrap-anywhere">
      <p v-if="opened.description" dir="auto" class="whitespace-pre-line">{{ opened.description }}</p>
      <p v-if="opened.owner !== session.user?.emailAddress" class="text-sm text-muted">{{ t('sql.owner', { name: opened.owner }) }}</p>
      <p v-if="opened.trashedAt" class="font-bold">{{ t('sql.inTrash') }}</p>
      <p v-else-if="!mayEdit" class="text-sm text-muted">{{ t('sql.readOnly') }}</p>
      <p v-if="opened.hasParameters" class="font-bold">{{ t('sql.parameters') }}</p>
    </div>
    <div v-if="options.length > 1" class="mb-4 max-w-md">
      <FormField :label="t('sql.warehouse')"><SelectInput v-model="place" :options="options" /></FormField>
    </div>
    <div class="rounded border border-rule">
      <CodeEditor v-model="text" runs :names="names.source" language="SQL" :label="t('sql.statement')" class="[--least:8rem]" @run="run" />
    </div>
    <div class="mt-3 mb-6 flex flex-wrap items-center gap-3">
      <AppButton v-if="running" @click="stop">{{ t('sql.stop') }}</AppButton>
      <AppButton v-else variant="primary" :disabled="!text.trim() || opened?.hasParameters" @click="run">{{ t('sql.run') }}</AppButton>
      <AppButton v-if="!opened || mayEdit" :busy="saving" :disabled="opened ? !dirty : !text.trim()" @click="save">{{ t('action.save') }}</AppButton>
      <AppButton v-if="got?.columns.length" @click="exporting = true">{{ t('export.title') }}</AppButton>
      <p role="status" class="text-muted">{{ summary }}</p>
      <p role="status" class="text-muted">{{ status === 'saved' && !dirty ? t('notebooks.saved') : '' }}</p>
      <p role="alert" class="font-bold text-accent">{{ status && status !== 'saved' ? t(problems[status]) : '' }}</p>
    </div>
    <LoadingSpinner v-if="running" />
    <EmptyState v-else-if="problem" :title="t(problem.key)" :text="problem.said" />
    <template v-else-if="got?.columns.length">
      <TabList :label="t('sql.result')" class="mb-3" />
      <TabPanel tab="table">
        <DataTable :label="t('sql.result')" :columns="got.columns" :rows="shown" />
        <AppPager v-model:start="start" :total="got.rows.length" :size="size" />
      </TabPanel>
      <TabPanel tab="chart"><ResultChart v-if="tab === 'chart'" v-model="chart" :result="got" /></TabPanel>
    </template>
  </template>
  <ExportDialog v-if="exporting && got" v-model:open="exporting" :shown="got" :ran="ran" :name="opened?.name ?? ''" />
  <QueriesDialog v-model:open="listing" @restored="restored" />
  <QueryDialog v-if="naming" :key="form" v-model:open="naming" :from="opened" :copy="copying" :text="text" :warehouse="place" :chart="chart" @saved="named" />
  <ShareDialog v-if="sharing && opened" :key="`share-${form}`" v-model:open="sharing" :query="opened" />
  <AppDialog v-model:open="deleting" :busy="!!removing && removing === opened?.id" :title="t('sql.deleteTitle')">
    <p class="mb-3 wrap-anywhere"><bdi class="font-bold">{{ opened?.name }}</bdi></p>
    <p>{{ t('sql.deleteText') }}</p>
    <p role="alert" class="font-bold text-accent">{{ removeFailed ? t('error.save') : '' }}</p>
    <template #footer="{ close }">
      <AppButton @click="close">{{ t('action.cancel') }}</AppButton>
      <AppButton variant="danger" :busy="!!removing && removing === opened?.id" @click="remove">{{ t('action.delete') }}</AppButton>
    </template>
  </AppDialog>
</template>
