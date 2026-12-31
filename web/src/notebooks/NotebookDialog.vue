<script setup lang="ts">
import { computed, nextTick, onMounted, ref, useTemplateRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, compatible } from '../api/client'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import EmptyState from '../ui/EmptyState.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import { fromBase64, newCell, readNotebook, toBase64, writeNotebook, type Language, type Notebook } from './notebook'
import NotebookCell from './NotebookCell.vue'

// One notebook. Running it comes with B2.
const props = defineProps<{ path: string }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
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
const status = ref<'saved' | 'conflict' | 'refused' | 'failed'>()
let id = 0
const now = computed(() => (notebook.value ? writeNotebook(notebook.value as Notebook) : ''))
const dirty = computed(() => now.value !== saved.value)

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
    if (versions.data) {
      const current = versions.data.currentVersion
      const { data } = await api.GET('/datawell/1/workspace/objects/{objectId}/versions/{version}', { params: { path: { objectId: id, version: current }, query: { format: 'JUPYTER' } } })
      content = data?.content
      language.value = data?.language ?? language.value
      version.value = current
    } else if (versions.response.status === 403) {
      version.value = undefined
      content = (await compatible.GET('/api/2.0/workspace/export', { params: { query: { ...query, format: 'JUPYTER' } } })).data?.content
    }
    if (content === undefined) return void (problem.value = 'failed')
    notebook.value = readNotebook(fromBase64(content))
    saved.value = now.value
  } catch {
    problem.value = 'failed'
  }
}
onMounted(load)

async function save() {
  if (busy.value || !version.value || !dirty.value) return
  busy.value = true
  status.value = undefined
  const sent = now.value
  try {
    const { data, response } = await api.PUT('/datawell/1/workspace/objects/{objectId}/content', {
      params: { path: { objectId: id } }, body: { baseVersion: version.value, content: toBase64(sent), format: 'JUPYTER', language: language.value },
    })
    if (data) {
      version.value = data.version
      saved.value = sent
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
      <p class="mb-4 text-sm text-muted">{{ t(version ? 'notebooks.noRunning' : 'notebooks.readOnly') }}</p>
      <ol ref="list" class="grid grid-cols-1 gap-4">
        <NotebookCell v-for="(cell, i) in notebook.cells" :key="cell.key" :cell="cell" :language="language" :number="i + 1" :last="i === notebook.cells.length - 1"
          :readonly="!version" @change="write(i, $event)" @move="move(i, $event)" @remove="remove(i)" />
      </ol>
      <div v-if="version" class="mt-4 flex flex-wrap gap-2">
        <AppButton @click="add('code')">{{ t('notebooks.addCode') }}</AppButton>
        <AppButton @click="add('markdown')">{{ t('notebooks.addText') }}</AppButton>
      </div>
    </template>
    <template v-if="notebook && version" #footer>
      <p role="status" class="grow text-muted">{{ status === 'saved' && !dirty ? t('notebooks.saved') : '' }}</p>
      <p role="alert" class="font-bold text-accent">{{ status === 'conflict' ? t('notebooks.conflict') : status === 'refused' ? t('notebooks.refused') : status === 'failed' ? t('error.save') : '' }}</p>
      <AppButton variant="primary" :busy="busy" :disabled="!dirty" @click="save">{{ t('action.save') }}</AppButton>
    </template>
  </AppDialog>
</template>
