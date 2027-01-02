<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useTemplateRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, compatible } from '../api/client'
import { useDates } from '../app/dates'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import EmptyState from '../ui/EmptyState.vue'
import FormActions from '../ui/FormActions.vue'
import FormField from '../ui/FormField.vue'
import FormRow from '../ui/FormRow.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import SelectInput from '../ui/SelectInput.vue'
import { fromBase64, languageOf, lasting, newCell, readNotebook, toBase64, writeCell, writeNotebook, type Cell, type Language, type Notebook } from './notebook'
import EditJob from '../jobs/EditJob.vue'
import NotebookCell from './NotebookCell.vue'
import { useRunning } from './running'
import { fits, withResult } from './saved'

// One notebook: its cells, and running them.
const props = defineProps<{ path: string }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const { formatTime } = useDates()
// Once closed, nothing is unsaved any more, so that leaving doesn't ask a second time.
const open = ref(true)
watch(open, () => emit('close'), { flush: 'post' })
const list = useTemplateRef<HTMLElement>('list')
const notebook = ref<Notebook>()
const language = ref<Language>('PYTHON')
/** The version that this page started from. Without it, the notebook can only be read. */
const version = ref<number>()
const problem = ref<'missing' | 'failed'>()
const saved = ref('')
const busy = ref(false)
const planning = ref(false)
const status = ref<'saved' | 'conflict' | 'refused' | 'failed' | 'tooLarge'>()
let id = 0
const now = computed(() => (notebook.value ? writeNotebook(notebook.value as Notebook) : ''))
const dirty = computed(() => now.value !== saved.value)

/** The version on the page, to say who made it. Readers learn it only by asking before and
 * after the content. Without it, nobody is named. */
const shown = ref<number>()
const latestVersion = async () => (await api.GET('/datawell/1/notebooks/{id}/runs', { params: { path: { id: String(id) } } })).data?.version

async function load() {
  problem.value = undefined
  notebook.value = undefined
  try {
    const query = { path: props.path }
    const { data: about, response } = await compatible.GET('/api/2.0/workspace/get-status', { params: { query } })
    if (!about || about.object_type !== 'NOTEBOOK') return void (problem.value = response.status === 404 || about ? 'missing' : 'failed')
    id = Number(about.object_id)
    language.value = about.language ?? 'PYTHON'
    // Only people who may edit see the versions. The content comes with its number,
    // so that nobody else's save can slip in between the two.
    const versions = await api.GET('/datawell/1/workspace/objects/{objectId}/versions', { params: { path: { objectId: id } } })
    let content: string | undefined
    let before: number | undefined
    if (versions.data) {
      const current = versions.data.currentVersion
      const { data } = await api.GET('/datawell/1/workspace/objects/{objectId}/versions/{version}', { params: { path: { objectId: id, version: current }, query: { format: 'JUPYTER' } } })
      content = data?.content
      language.value = data?.language ?? language.value
      version.value = current
    } else if (versions.response.status === 403) {
      version.value = undefined
      before = await latestVersion()
      content = (await compatible.GET('/api/2.0/workspace/export', { params: { query: { ...query, format: 'JUPYTER' } } })).data?.content
    }
    if (content === undefined) return void (problem.value = 'failed')
    notebook.value = readNotebook(fromBase64(content))
    saved.value = now.value
    shown.value = version.value ?? (before && before === await latestVersion() ? before : undefined)
    void runs.open(id)
  } catch {
    problem.value = 'failed'
  }
}
onMounted(load)

const runs = useRunning()
const { mayRun, latest, results, session, clusters, cluster, starting, busy: running, trouble, silent, stopAsked } = runs
/** The server can't tell these cells apart when the notebook is opened again. */
const nameless = computed(() => mayRun.value && notebook.value?.cells.some((cell) => cell.file.cell_type === 'code' && !lasting(cell as Cell)))
/** What runs is what stands here now, also if it isn't saved. */
function run(from: number, to = from + 1) {
  const all = notebook.value!.cells as Notebook['cells']
  void runs.run(all.slice(from, to)
    .filter((cell) => cell.file.cell_type === 'code' && cell.text.trim() && languageOf(cell, language.value) !== 'MARKDOWN')
    .map((cell) => ({ cell: cell.id, language: language.value, text: cell.text })))
}
const clusterOptions = computed(() => clusters.value.map((one) => ({ value: one.cluster_id!, label: one.cluster_name || one.cluster_id! })))
/** Stopping usually takes a moment. If it doesn't work, only a restart helps. */
const time = ref(Date.now())
const clock = setInterval(() => { if (stopAsked.value) time.value = Date.now() }, 1000)
onBeforeUnmount(() => clearInterval(clock))
const stuck = computed(() => !!stopAsked.value && time.value - stopAsked.value > 10_000)
const ends = { stopped: 'notebooks.endedStopped', rights: 'notebooks.endedRights', crashed: 'notebooks.endedCrashed', lost: 'notebooks.endedLost', restarted: 'notebooks.endedRestarted' } as const
const troubles = { noCluster: 'notebooks.noCluster', refused: 'notebooks.refused', noStart: 'notebooks.noStart', full: 'notebooks.full', failed: 'notebooks.notRun' } as const
const says = computed(() => {
  if (starting.value.length) return t('notebooks.starting')
  if (silent.value) return t('notebooks.silent')
  if (stuck.value) return t('notebooks.stuck')
  if (session.value?.needs_restart && !session.value.ended_at) return t('notebooks.needsRestart')
  return session.value?.reason && !running.value ? t(ends[session.value.reason]) : ''
})

/** Results that can be saved: each belongs to the text that its cell has now. */
const savable = computed(() => !!notebook.value?.cells.some((cell) => fits(cell.text, results.value.get(cell.id))))
const sharing = ref(false)
const mostBytes = 10 << 20 // as the server has it
async function save(withResults = false) {
  if (busy.value || !version.value || !(dirty.value || withResults)) return
  status.value = undefined
  const written = (notebook.value!.cells as Cell[]).map((cell) => {
    const result = results.value.get(cell.id)
    const file = writeCell(cell)
    return { cell, file: withResults && file.cell_type === 'code' && fits(cell.text, result) ? withResult(file, result!) : file }
  })
  const sent = JSON.stringify({ ...notebook.value!.file, cells: written.map(({ file }) => file) })
  sharing.value = false
  if (new TextEncoder().encode(sent).length > mostBytes) return void (status.value = 'tooLarge')
  busy.value = true
  try {
    const { data, response } = await api.PUT('/datawell/1/workspace/objects/{objectId}/content', {
      params: { path: { objectId: id } }, body: { baseVersion: version.value, content: toBase64(sent), format: 'JUPYTER', language: language.value },
    })
    if (data) {
      version.value = shown.value = data.version
      latest.value = undefined // until the server says it again
      void runs.refresh()
      saved.value = sent
      // From now on this is the file. Old output doesn't come back with an old text.
      for (const { cell, file } of written) cell.file = file
    }
    status.value = data ? 'saved' : response.status === 409 ? 'conflict' : response.status === 403 || response.status === 404 ? 'refused' : 'failed'
  } catch {
    status.value = 'failed'
  }
  busy.value = false
}

const cells = () => notebook.value!.cells
function write(at: number, text: string) {
  cells()[at]!.text = text
  status.value = undefined
}
async function add(kind: 'code' | 'markdown') {
  cells().push(newCell(kind, notebook.value as Notebook))
  await nextTick()
  list.value?.lastElementChild?.scrollIntoView({ block: 'nearest' })
}
/** The menu that was used moves or goes away with its cell. */
async function focus(at: number) {
  await nextTick()
  const all = list.value?.querySelectorAll<HTMLElement>('[aria-haspopup=menu]')
  all?.[Math.min(at, all.length - 1)]?.focus()
}
function move(at: number, by: -1 | 1) {
  const [cell] = cells().splice(at, 1)
  cells().splice(at + by, 0, cell!)
  void focus(at + by)
}
function remove(at: number) {
  cells().splice(at, 1)
  void focus(at)
}
</script>

<template>
  <AppDialog v-model:open="open" large :title="path" :dirty="dirty">
    <template #title><bdi class="tracking-normal normal-case">{{ path.slice(path.lastIndexOf('/') + 1) }}</bdi></template>
    <EmptyState v-if="problem === 'missing'" :title="t('notebooks.missing')" :text="t('notebooks.missingText')" />
    <EmptyState v-else-if="problem" :title="t('error.title')" :text="t('error.text')"><AppButton @click="load">{{ t('error.retry') }}</AppButton></EmptyState>
    <LoadingSpinner v-else-if="!notebook" />
    <template v-else>
      <p v-if="!version || !mayRun" class="mb-4 text-sm text-muted">{{ t(version ? 'notebooks.mayNotRun' : 'notebooks.readOnly') }}</p>
      <div v-if="mayRun" class="mb-4 grid gap-2">
        <FormRow>
          <FormField v-if="clusters.length > 1" :label="t('notebooks.cluster')"><SelectInput :model-value="cluster" :options="clusterOptions" :disabled="running" @update:model-value="cluster = $event" /></FormField>
          <FormActions>
            <AppButton :disabled="starting.length > 0" @click="run(0, notebook.cells.length)">{{ t('notebooks.runAll') }}</AppButton>
            <AppButton :disabled="!running" @click="runs.stop">{{ t('sql.stop') }}</AppButton>
            <AppButton :disabled="!session || !!session.ended_at" @click="runs.restart">{{ t('notebooks.restart') }}</AppButton>
            <AppButton :disabled="dirty" @click="planning = true">{{ t('edit.schedule') }}</AppButton>
          </FormActions>
        </FormRow>
        <p v-if="latest && latest.version !== shown" class="text-sm font-bold">{{ t('notebooks.newer') }}</p>
        <p v-else-if="latest?.by && latest.at" class="text-sm text-muted">{{ t('notebooks.changedBy', { name: latest.by, date: formatTime(latest.at) }) }}</p>
        <p v-if="nameless" class="text-sm text-muted">{{ t('notebooks.nameless') }}</p>
        <p role="status" class="text-sm text-muted">{{ says }}</p>
        <p role="alert" class="font-bold text-accent">{{ trouble ? t(troubles[trouble]) : '' }}</p>
      </div>
      <ol ref="list" class="grid grid-cols-1 gap-4">
        <NotebookCell v-for="(cell, i) in notebook.cells" :key="cell.key" :cell="cell" :language="language" :number="i + 1" :last="i === notebook.cells.length - 1"
          :readonly="!version" :runs="mayRun" :waits="starting.includes(cell.id)" :result="results.get(cell.id)" @run="run(i)" @change="write(i, $event)" @move="move(i, $event)" @remove="remove(i)" />
      </ol>
      <div v-if="version" class="mt-4 flex flex-wrap gap-2">
        <AppButton @click="add('code')">{{ t('notebooks.addCode') }}</AppButton>
        <AppButton @click="add('markdown')">{{ t('notebooks.addText') }}</AppButton>
      </div>
      <EditJob v-if="planning" :notebook="path" @close="planning = false" @saved="planning = false" />
      <AppDialog v-model:open="sharing" :title="t('notebooks.saveResults')">
        <p>{{ t('notebooks.saveResultsText') }}</p>
        <template #footer="{ close }">
          <AppButton @click="close">{{ t('action.cancel') }}</AppButton>
          <AppButton variant="primary" @click="save(true)">{{ t('action.save') }}</AppButton>
        </template>
      </AppDialog>
    </template>
    <template v-if="notebook && version" #footer>
      <p role="status" class="grow text-muted">{{ status === 'saved' && !dirty ? t('notebooks.saved') : '' }}</p>
      <p role="alert" class="font-bold text-accent">{{ status === 'conflict' ? t('notebooks.conflict') : status === 'refused' ? t('notebooks.refused') : status === 'tooLarge' ? t('notebooks.tooLarge') : status === 'failed' ? t('error.save') : '' }}</p>
      <AppButton v-if="savable" :disabled="busy || running" @click="sharing = true">{{ t('notebooks.saveResults') }}</AppButton>
      <AppButton variant="primary" :busy="busy" :disabled="!dirty" @click="save()">{{ t('action.save') }}</AppButton>
    </template>
  </AppDialog>
</template>
