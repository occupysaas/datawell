<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { compatible, type CompatibleSchemas } from '../api/client'
import { useDates } from '../app/dates'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import DataTable from '../ui/DataTable.vue'
import EmptyState from '../ui/EmptyState.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import TabPanel from '../ui/TabPanel.vue'
import { quoted, readableSize, sparkTime } from './names'
import { runStatement, StatementError, type Rows } from '../sql/statement'

// One table: its columns, some rows, its size and history, and who may use it.
const props = defineProps<{ name: string }>()
const emit = defineEmits<{ close: [] }>()
const { t, locale } = useI18n()
const { formatTime } = useDates()
const open = ref(true)
watch(open, (now) => { if (!now) emit('close') })
const tab = ref('')
const names = { columns: 'catalog.columns', rows: 'catalog.rows', details: 'catalog.details', access: 'catalog.access' } as const
const tabs = computed(() => Object.entries(names).map(([key, name]) => ({ key, label: t(name) })))

const table = ref<CompatibleSchemas['CatalogTableInfo']>()
const problem = ref<'missing' | 'failed'>()
async function load() {
  problem.value = undefined
  try {
    const { data, response } = await compatible.GET('/api/2.1/unity-catalog/tables/{full_name}', { params: { path: { full_name: props.name } } })
    table.value = data
    if (!data) problem.value = response.status === 404 ? 'missing' : 'failed'
  } catch {
    problem.value = 'failed'
  }
}
onMounted(load)
const facts = computed(() => [
  { label: 'catalog.owner', value: table.value?.owner },
  { label: 'catalog.format', value: table.value?.data_source_format },
  { label: 'catalog.created', value: table.value?.created_at ? formatTime(new Date(Number(table.value.created_at)).toISOString()) : undefined },
].filter((fact) => fact.value))
const columns = computed(() => (table.value?.columns ?? []).map((c) => [c.name ?? '', c.type_text ?? '', c.comment ?? '']))

// Rows and details come from SQL. The first one can start an environment, so someone has
// to ask for it. After that, the other loads when its tab opens.
const ending = new AbortController()
onBeforeUnmount(() => ending.abort())
interface Part { busy: boolean; error?: StatementError; got?: Rows[] }
const parts = ref<Record<'rows' | 'details', Part>>({ rows: { busy: false }, details: { busy: false } })
const started = ref(false)
async function ask(which: 'rows' | 'details') {
  const part = parts.value[which]
  if (part.busy || !table.value) return
  part.busy = true
  part.error = undefined
  const name = quoted([table.value.catalog_name!, table.value.schema_name!, table.value.name!])
  const statements = which === 'rows' ? [`SELECT * FROM ${name} LIMIT 100`] : [`DESCRIBE DETAIL ${name}`, `DESCRIBE HISTORY ${name} LIMIT 100`]
  try {
    const got: Rows[] = []
    for (const statement of statements) got.push(await runStatement(statement, ending.signal))
    part.got = got
    started.value = true
  } catch (error) {
    part.error = error instanceof StatementError ? error : new StatementError('catalog.noAnswer')
  }
  part.busy = false
}
watch(tab, (now) => {
  if (now === 'access' && !access.value) void loadAccess()
  if ((now === 'rows' || now === 'details') && started.value && !parts.value[now].got) void ask(now)
})
/** The values of some columns, whatever order Spark gives them in. */
const pick = (from: Rows | undefined, names: string[]) => (from?.rows ?? []).map((row) => names.map((name) => row[from!.columns.indexOf(name)] ?? null))
const size = computed(() => {
  const [row] = pick(parts.value.details.got?.[0], ['sizeInBytes', 'numFiles', 'lastModified'])
  if (!row) return []
  const [bytes, files, changed] = row
  return [
    { label: 'catalog.size', value: bytes ? readableSize(Number(bytes), locale.value) : undefined },
    { label: 'catalog.files', value: files ? new Intl.NumberFormat(locale.value).format(Number(files)) : undefined },
    { label: 'catalog.changed', value: sparkTime(changed) && formatTime(sparkTime(changed)) },
  ].filter((fact) => fact.value)
})
const history = computed(() => pick(parts.value.details.got?.[1], ['version', 'timestamp', 'operation'])
  .map(([version, time, what]) => [version ?? null, sparkTime(time) ? formatTime(sparkTime(time)) : time ?? null, what ?? null]))

const access = ref<{ who: string; right: string; from: string }[]>()
const accessFailed = ref(false)
async function loadAccess() {
  accessFailed.value = false
  const found: { who: string; right: string; from: string }[] = []
  let token: string | undefined
  try {
    do {
      const { data } = await compatible.GET('/api/2.1/unity-catalog/effective-permissions/{securable_type}/{full_name}', {
        params: { path: { securable_type: 'TABLE', full_name: props.name }, query: { max_results: 100, page_token: token } },
      })
      if (!data) throw new Error()
      for (const one of data.privilege_assignments ?? []) {
        for (const right of one.privileges ?? []) found.push({ who: one.principal ?? '', right: right.privilege ?? '', from: right.inherited_from_name ?? '' })
      }
      token = data.next_page_token || undefined
    } while (token && found.length < 5000)
    access.value = found
  } catch {
    accessFailed.value = true
  }
}
</script>

<template>
  <AppDialog v-model:open="open" v-model:tab="tab" large :title="name" :tabs="table ? tabs : undefined">
    <template #title><bdi class="tracking-normal normal-case">{{ name }}</bdi></template>
    <EmptyState v-if="problem === 'missing'" :title="t('catalog.missing')" :text="t('catalog.missingText')" />
    <EmptyState v-else-if="problem" :title="t('error.title')" :text="t('error.text')"><AppButton @click="load">{{ t('error.retry') }}</AppButton></EmptyState>
    <LoadingSpinner v-else-if="!table" />
    <template v-else>
      <TabPanel tab="columns">
        <p v-if="table.comment" dir="auto" class="mb-4 max-w-prose wrap-anywhere">{{ table.comment }}</p>
        <dl class="mb-4 grid gap-x-6 gap-y-2 sm:grid-cols-3">
          <div v-for="fact in facts" :key="fact.label"><dt class="text-sm text-muted">{{ t(fact.label) }}</dt><dd class="wrap-anywhere"><bdi>{{ fact.value }}</bdi></dd></div>
        </dl>
        <EmptyState v-if="!columns.length" quiet :title="t('catalog.noColumns')" />
        <DataTable v-else :label="t('catalog.columns')" :columns="[t('field.name'), t('catalog.type'), t('catalog.comment')]" :rows="columns" />
      </TabPanel>
      <TabPanel v-for="which in (['rows', 'details'] as const)" :key="which" :tab="which">
        <template v-if="parts[which].busy">
          <LoadingSpinner />
          <p role="status" class="mt-2 text-muted">{{ started ? '' : t('catalog.starting') }}</p>
        </template>
        <EmptyState v-else-if="parts[which].error" :title="t(parts[which].error!.key)" :text="parts[which].error!.said"><AppButton @click="ask(which)">{{ t('error.retry') }}</AppButton></EmptyState>
        <EmptyState v-else-if="!parts[which].got" quiet :title="t(which === 'rows' ? 'catalog.rowsAsk' : 'catalog.detailsAsk')" :text="t('catalog.askText')">
          <AppButton variant="primary" @click="ask(which)">{{ t('catalog.show') }}</AppButton>
        </EmptyState>
        <template v-else-if="which === 'rows'">
          <EmptyState v-if="!parts.rows.got![0]!.rows.length" quiet :title="t('catalog.noRows')" />
          <template v-else>
            <p class="mb-2 text-sm text-muted">{{ t('catalog.rowsText') }}</p>
            <DataTable :label="t('catalog.rows')" :columns="parts.rows.got![0]!.columns" :rows="parts.rows.got![0]!.rows" />
          </template>
        </template>
        <template v-else>
          <dl class="mb-4 grid gap-x-6 gap-y-2 sm:grid-cols-3">
            <div v-for="fact in size" :key="fact.label"><dt class="text-sm text-muted">{{ t(fact.label) }}</dt><dd>{{ fact.value }}</dd></div>
          </dl>
          <h3 class="mb-2 font-bold">{{ t('catalog.history') }}</h3>
          <DataTable :label="t('catalog.history')" :columns="[t('catalog.version'), t('catalog.time'), t('catalog.operation')]" :rows="history" />
        </template>
      </TabPanel>
      <TabPanel tab="access">
        <EmptyState v-if="accessFailed" :title="t('error.title')" :text="t('error.text')"><AppButton @click="loadAccess">{{ t('error.retry') }}</AppButton></EmptyState>
        <LoadingSpinner v-else-if="!access" />
        <template v-else>
          <p class="mb-2 max-w-prose text-sm text-muted">{{ t('catalog.accessText') }}</p>
          <EmptyState v-if="!access.length" quiet :title="t('catalog.noAccess')" />
          <DataTable v-else :label="t('catalog.access')" :columns="[t('catalog.who'), t('catalog.right'), t('catalog.from')]" :rows="access.map((a) => [a.who, a.right, a.from || t('catalog.here')])" />
        </template>
      </TabPanel>
    </template>
  </AppDialog>
</template>
