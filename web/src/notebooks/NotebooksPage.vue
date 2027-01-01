<script setup lang="ts">
import { computed, onMounted, ref, useTemplateRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { api, compatible, type CompatibleSchemas } from '../api/client'
import { useDates } from '../app/dates'
import { catchFocus, focusError } from '../app/focus'
import { collator } from '../i18n'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import AppIcon from '../ui/AppIcon.vue'
import AppPager from '../ui/AppPager.vue'
import ChoiceMenu from '../ui/ChoiceMenu.vue'
import EmptyState from '../ui/EmptyState.vue'
import FormField from '../ui/FormField.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import PageHeader from '../ui/PageHeader.vue'
import SelectInput from '../ui/SelectInput.vue'
import TextInput from '../ui/TextInput.vue'
import type { Language } from './notebook'
import FileDialog from './FileDialog.vue'
import NotebookDialog from './NotebookDialog.vue'

// The address includes the folder and any open notebook or file.
interface Entry { id: number; path: string; name: string; folder: boolean; file: boolean; language?: string; modified?: string }
const { t } = useI18n()
const { formatTime } = useDates()
const route = useRoute()
const router = useRouter()
const size = 100
const nameOf = (path: string) => path.slice(path.lastIndexOf('/') + 1)
const parentOf = (path: string) => path.slice(0, path.lastIndexOf('/')) || '/'
const inside = (folder: string, name: string) => `${folder === '/' ? '' : folder}/${name}`
const asked = computed(() => (typeof route.query.path === 'string' && route.query.path.startsWith('/') ? route.query.path : '/'))
const opened = computed(() => (route.params.open ? asked.value : ''))
const folder = computed(() => (opened.value ? parentOf(opened.value) : asked.value))
const to = (path: string, isFolder = true, file = false) => ({ path: isFolder ? '/notebooks' : file ? '/notebooks/file' : '/notebooks/open', query: path === '/' ? {} : { path } })
const crumbs = computed(() => folder.value.split('/').filter(Boolean).map((name, i, all) => ({ name, path: `/${all.slice(0, i + 1).join('/')}` })))
// These are always there.
const fixed = (entry: Entry) => folder.value === '/' || parentOf(entry.path) === '/Users'

const content = useTemplateRef<HTMLElement>('content')
const entries = ref<Entry[]>()
const shared = ref<Entry[]>([])
const problem = ref<'missing' | 'failed'>()
const start = ref(0)
const languages = { PYTHON: 'Python', SQL: 'SQL', SCALA: 'Scala', R: 'R' }
const fromList = (o: CompatibleSchemas['WorkspaceObjectInfo']): Entry => ({
  id: Number(o.object_id), path: o.path ?? '', name: nameOf(o.path ?? ''), folder: o.object_type === 'DIRECTORY', file: o.object_type === 'FILE',
  language: o.language && languages[o.language], modified: o.modified_at ? new Date(Number(o.modified_at)).toISOString() : undefined,
})
let latest = 0
async function load() {
  const mine = ++latest
  const path = folder.value
  try {
    const [found, others] = await Promise.all([
      compatible.GET('/api/2.0/workspace/list', { params: { query: { path } } }),
      path === '/' ? api.GET('/datawell/1/workspace/shared') : undefined,
    ])
    if (mine !== latest) return
    problem.value = found.data ? undefined : found.response.status === 404 ? 'missing' : 'failed'
    entries.value = (found.data?.objects ?? []).map(fromList).sort((a, b) => Number(b.folder) - Number(a.folder) || collator.value.compare(a.name, b.name))
    shared.value = (others?.data?.objects ?? []).map((o) => ({ id: o.objectId, path: o.path, name: o.name, folder: o.kind === 'directories', file: o.kind === 'files', language: o.language && languages[o.language], modified: o.modifiedAt }))
    start.value = Math.min(start.value, Math.max(0, Math.ceil(entries.value.length / size) - 1) * size)
  } catch {
    if (mine === latest) problem.value = 'failed'
  }
}
function reload() {
  entries.value = problem.value = undefined
  return load()
}
watch(folder, () => {
  // A small dialog is about something in the folder that was left.
  open.value = false
  start.value = 0
  void reload()
})
onMounted(load)
const lists = computed(() => [
  { title: '', entries: (entries.value ?? []).slice(start.value, start.value + size) },
  { title: t('notebooks.shared'), entries: shared.value },
].filter((list) => list.entries.length))

// One small dialog: for something new, another name, or deleting.
type Task = 'folder' | 'notebook' | 'rename' | 'delete'
const titles = { folder: 'notebooks.addFolder', notebook: 'notebooks.add', rename: 'notebooks.rename', delete: 'notebooks.delete' } as const
const task = ref<Task>('folder')
const chosen = ref<Entry>()
const open = ref(false)
const name = ref('')
const language = ref<Language>('PYTHON')
const nameError = ref('')
const failed = ref('')
const busy = ref(false)
// Counts the uses of the dialog, so that a slow answer only closes its own.
let use = 0
const languageOptions = Object.entries(languages).map(([value, label]) => ({ value, label }))
const menu = computed(() => [{ value: 'rename', label: t('notebooks.rename') }, { value: 'delete', label: t('action.delete') }])
function begin(what: Task, entry?: Entry) {
  use++
  busy.value = false
  task.value = what
  chosen.value = entry
  name.value = what === 'rename' ? entry!.name : ''
  language.value = 'PYTHON'
  nameError.value = failed.value = ''
  open.value = true
}
const changed = computed(() => task.value !== 'delete' && name.value !== (task.value === 'rename' ? chosen.value?.name : ''))

async function send(path: string) {
  if (task.value === 'folder') return compatible.POST('/api/2.0/workspace/mkdirs', { body: { path } })
  if (task.value === 'notebook') return compatible.POST('/api/2.0/workspace/import', { body: { path, format: 'SOURCE', language: language.value, content: '' } })
  if (task.value === 'rename') return api.POST('/datawell/1/workspace/objects/{objectId}/move', { params: { path: { objectId: chosen.value!.id } }, body: { destinationPath: path } })
  // Deleting goes by path, and something else may stand there by now.
  const now = await compatible.GET('/api/2.0/workspace/get-status', { params: { query: { path: chosen.value!.path } } })
  if (!now.data || Number(now.data.object_id) !== chosen.value!.id) return { response: now.data ? new Response(null, { status: 404 }) : now.response }
  return compatible.POST('/api/2.0/workspace/delete', { body: { path: chosen.value!.path, recursive: chosen.value!.folder } })
}
async function save() {
  if (busy.value) return
  const wanted = name.value.trim()
  const path = inside(task.value === 'rename' ? parentOf(chosen.value!.path) : folder.value, wanted)
  if (task.value !== 'delete') {
    if (!wanted || wanted.length > 255 || wanted.includes('/') || wanted === '.' || wanted === '..') nameError.value = t('notebooks.nameWrong')
    // An existing folder is no mistake for the server, but it isn't a new one.
    else if (entries.value?.some((e) => e.name === wanted && e.id !== chosen.value?.id)) nameError.value = t('notebooks.taken')
    else nameError.value = ''
    if (nameError.value) return focusError('#workspace')
  }
  busy.value = true
  failed.value = ''
  const [mine, what] = [use, task.value]
  const current = () => mine === use && open.value
  try {
    const { response } = await send(path)
    // 404: someone else deleted it, which is just as good.
    if (response.ok || (what === 'delete' && response.status === 404)) {
      await load()
      if (!current()) return
      busy.value = open.value = false
      if (what === 'notebook') await router.push(to(path, false))
      else void catchFocus(() => content.value?.querySelector<HTMLElement>('button, a'))
    } else if (!current()) return
    else if (response.status === 409) {
      nameError.value = t('notebooks.taken')
      void focusError('#workspace')
    } else failed.value = t(response.status === 403 || response.status === 404 ? 'notebooks.refused' : 'error.save')
  } catch {
    if (current()) failed.value = t('error.save')
  }
  if (mine === use) busy.value = false
}
async function close() {
  await router.push(to(folder.value))
  void load() // the time of the last change is another one now
}
</script>

<template>
  <PageHeader :title="t('nav.notebooks')">
    <AppButton @click="begin('folder')">{{ t('notebooks.addFolder') }}</AppButton>
    <AppButton variant="primary" @click="begin('notebook')">{{ t('notebooks.add') }}</AppButton>
  </PageHeader>
  <nav :aria-label="t('notebooks.folder')" class="mb-4">
    <ol class="flex flex-wrap items-center gap-x-2 wrap-anywhere">
      <li v-for="(crumb, i) in [{ name: t('notebooks.all'), path: '/' }, ...crumbs]" :key="crumb.path" class="flex min-h-11 items-center gap-2">
        <span v-if="i" aria-hidden="true" class="text-muted">/</span>
        <RouterLink :to="to(crumb.path)" :aria-current="crumb.path === folder ? 'page' : undefined" class="font-bold underline underline-offset-4 aria-[current=page]:no-underline"><bdi>{{ crumb.name }}</bdi></RouterLink>
      </li>
    </ol>
  </nav>
  <div ref="content">
    <EmptyState v-if="problem === 'missing'" :title="t('notebooks.missing')" :text="t('notebooks.missingText')" />
    <EmptyState v-else-if="problem" :title="t('error.title')" :text="t('error.text')"><AppButton @click="reload">{{ t('error.retry') }}</AppButton></EmptyState>
    <LoadingSpinner v-else-if="!entries" />
    <EmptyState v-else-if="!lists.length" quiet :title="t('notebooks.empty')" />
    <template v-else>
      <section v-for="list in lists" :key="list.title" class="mb-6">
        <h2 v-if="list.title" class="mb-2 text-lg">{{ list.title }}</h2>
        <ul>
          <li v-for="entry in list.entries" :key="entry.path" class="flex items-center gap-3 border-t border-hair py-2 wrap-anywhere">
            <AppIcon :name="entry.folder ? 'folder' : entry.file ? 'file' : 'notebook'" class="text-muted" />
            <div class="min-w-0 grow">
              <RouterLink :to="to(entry.path, entry.folder, entry.file)" class="inline-block py-1 font-bold underline-offset-4 hover:underline"><bdi>{{ list.title ? entry.path : entry.name }}</bdi></RouterLink>
              <p v-if="!entry.folder" class="text-sm text-muted">{{ entry.file ? t('notebooks.file') : entry.language }}<template v-if="entry.modified"> · {{ t('notebooks.changed', { date: formatTime(entry.modified) }) }}</template></p>
            </div>
            <ChoiceMenu v-if="list.title || !fixed(entry)" icon="more" :label="t('notebooks.actions', { name: entry.name })" :options="menu" @choose="begin($event as Task, entry)" />
          </li>
        </ul>
        <AppPager v-if="!list.title" v-model:start="start" :total="entries.length" :size="size" />
      </section>
    </template>
  </div>
  <AppDialog v-model:open="open" :title="t(titles[task])" :dirty="changed">
    <form id="workspace" novalidate class="grid gap-4" @submit.prevent="save">
      <template v-if="task === 'delete'">
        <p class="wrap-anywhere"><bdi class="font-bold">{{ chosen?.name }}</bdi></p>
        <p>{{ t(chosen?.folder ? 'notebooks.deleteFolderText' : 'notebooks.deleteText') }}</p>
      </template>
      <template v-else>
        <FormField :label="t('field.name')" :error="nameError"><TextInput v-model="name" dir="auto" autocomplete="off" /></FormField>
        <FormField v-if="task === 'notebook'" :label="t('notebooks.language')"><SelectInput :model-value="language" :options="languageOptions" @update:model-value="language = $event as Language" /></FormField>
      </template>
      <p role="alert" class="font-bold text-accent">{{ failed }}</p>
    </form>
    <template #footer="{ close }">
      <AppButton @click="close">{{ t('action.cancel') }}</AppButton>
      <AppButton type="submit" form="workspace" :busy="busy" :variant="task === 'delete' ? 'danger' : 'primary'">{{ t(task === 'delete' ? 'action.delete' : 'action.save') }}</AppButton>
    </template>
  </AppDialog>
  <FileDialog v-if="opened && route.params.open === 'file'" :key="opened" :path="opened" @close="close" />
  <NotebookDialog v-else-if="opened" :key="opened" :path="opened" @close="close" />
</template>
