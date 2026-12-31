<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, type Schemas } from '../api/client'
import { useDates } from '../app/dates'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import AppPager from '../ui/AppPager.vue'
import EmptyState from '../ui/EmptyState.vue'
import FormField from '../ui/FormField.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import TabPanel from '../ui/TabPanel.vue'
import TextInput from '../ui/TextInput.vue'

// Saved queries to open: one's own, those that others shared, and the trash.
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ restored: [id: string] }>()
const { t } = useI18n()
const { formatTime } = useDates()
const size = 25
const lists = { mine: { title: 'sql.mine', empty: 'sql.noneMine' }, shared: { title: 'notebooks.shared', empty: 'sql.noneShared' }, trash: { title: 'sql.trash', empty: 'sql.noneTrash' } } as const
type Scope = keyof typeof lists
const scopes = Object.keys(lists) as Scope[]
const tabs = computed(() => scopes.map((key) => ({ key, label: t(lists[key].title) })))
const tab = ref('')
const scope = computed(() => (tab.value || 'mine') as Scope)
const wanted = ref('')
const start = ref(0)
const page = ref<Schemas['SavedQueriesPage']>()
const problem = ref('')
const busy = ref('')
const failed = ref('')
let latest = 0

async function load() {
  const mine = ++latest
  page.value = undefined
  problem.value = ''
  try {
    const { data, response } = await api.GET('/datawell/1/query', { params: { query: { scope: scope.value, query: wanted.value.trim(), startAt: start.value, maxResults: size } } })
    if (mine !== latest) return
    // The last query on a page can be gone.
    if (data && !data.values.length && start.value) return void (start.value = Math.max(0, start.value - size))
    page.value = data
    if (!data) problem.value = response.status === 403 ? 'catalog.noSql' : 'error.title'
  } catch {
    if (mine === latest) problem.value = 'error.title'
  }
}
function again() {
  if (start.value) start.value = 0
  else void load()
}
watch(open, (now) => {
  latest++
  wanted.value = failed.value = ''
  if (now) again()
}, { immediate: true })
watch(start, () => { if (open.value) void load() })
watch(scope, () => {
  failed.value = ''
  if (open.value) again()
})
watch(wanted, (_, __, cleanup) => {
  if (!open.value) return
  const soon = setTimeout(again, 300)
  cleanup(() => clearTimeout(soon))
})

async function restore(id: string) {
  if (busy.value) return
  busy.value = id
  failed.value = ''
  try {
    const { response } = await api.POST('/datawell/1/query/{queryId}/restore', { params: { path: { queryId: id } } })
    if (response.ok) emit('restored', id)
    // 404: the 30 days are over, or someone took away the right to.
    if (response.ok || response.status === 404) await load()
    else failed.value = id
  } catch {
    failed.value = id
  }
  busy.value = ''
}
</script>

<template>
  <AppDialog v-model:open="open" v-model:tab="tab" large :title="t('sql.saved')" :tabs="tabs">
    <TabPanel v-for="one in scopes" :key="one" :tab="one">
      <p v-if="one === 'trash'" class="mb-4 max-w-prose text-muted">{{ t('sql.trashText') }}</p>
      <div class="max-w-md"><FormField :label="t('sql.find')"><TextInput v-model="wanted" type="search" dir="auto" autocomplete="off" /></FormField></div>
      <template v-if="one === scope">
        <EmptyState v-if="problem" :title="t(problem)" :text="problem === 'error.title' ? t('error.text') : undefined"><AppButton @click="load">{{ t('error.retry') }}</AppButton></EmptyState>
        <LoadingSpinner v-else-if="!page" />
        <EmptyState v-else-if="!page.values.length" quiet :title="t(wanted.trim() ? 'sql.noneFound' : lists[one].empty)" />
        <template v-else>
          <ul>
            <li v-for="q in page.values" :key="q.id" class="flex flex-wrap items-center gap-2 border-t border-hair py-2 wrap-anywhere">
              <div class="min-w-0 grow basis-64">
                <p v-if="one === 'trash'" :id="`query-${q.id}`" class="font-bold"><bdi>{{ q.name }}</bdi></p>
                <RouterLink v-else :to="`/sql/${q.id}`" class="inline-block py-1 font-bold underline-offset-4 hover:underline" @click="open = false"><bdi>{{ q.name }}</bdi></RouterLink>
                <p v-if="q.description" class="line-clamp-2 text-sm"><bdi>{{ q.description }}</bdi></p>
                <p class="text-sm text-muted"><template v-if="one !== 'mine'"><bdi>{{ q.owner }}</bdi> · </template>{{ t('notebooks.changed', { date: formatTime(q.updatedAt) }) }}</p>
                <p role="alert" class="text-sm font-bold text-accent">{{ failed === q.id ? t('error.save') : '' }}</p>
              </div>
              <AppButton v-if="one === 'trash'" :busy="busy === q.id" :disabled="!!busy && busy !== q.id" :aria-describedby="`query-${q.id}`" @click="restore(q.id)">{{ t('sql.restore') }}</AppButton>
            </li>
          </ul>
          <AppPager v-model:start="start" :total="page.total" :size="size" />
        </template>
      </template>
    </TabPanel>
  </AppDialog>
</template>
