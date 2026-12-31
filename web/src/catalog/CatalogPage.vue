<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { compatible } from '../api/client'
import { collator } from '../i18n'
import AppButton from '../ui/AppButton.vue'
import AppIcon from '../ui/AppIcon.vue'
import AppPager from '../ui/AppPager.vue'
import EmptyState from '../ui/EmptyState.vue'
import FormField from '../ui/FormField.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import PageHeader from '../ui/PageHeader.vue'
import TextInput from '../ui/TextInput.vue'
import TableDialog from './TableDialog.vue'

// Catalogs, the schemas in one, and the tables in one of those. The place is in the
// address, as a name with dots, and so is an open table.
interface Entry { name: string; full: string; comment: string }
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const size = 100
const asked = computed(() => (typeof route.query.name === 'string' ? route.query.name.split('.').filter(Boolean) : []))
const opened = computed(() => (route.params.open && asked.value.length === 3 ? asked.value.join('.') : ''))
const place = computed(() => asked.value.slice(0, 2))
const key = computed(() => place.value.join('.'))
const to = (full: string) => ({ path: full.split('.').length === 3 ? '/catalog/open' : '/catalog', query: full ? { name: full } : {} })
const crumbs = computed(() => place.value.map((name, i, all) => ({ name, full: all.slice(0, i + 1).join('.') })))

const entries = ref<Entry[]>()
const problem = ref<'missing' | 'off' | 'failed'>()
const start = ref(0)
const wanted = ref('')
const searching = computed(() => (place.value.length === 1 ? wanted.value.trim() : ''))

type Page = { list?: { name?: string; full_name?: string; comment?: string }[]; next?: string; status: number }
async function page(token?: string): Promise<Page> {
  const [catalog_name, schema_name] = place.value as [string, string]
  const query = { max_results: 100, page_token: token }
  if (!catalog_name) {
    const { data, response } = await compatible.GET('/api/2.1/unity-catalog/catalogs', { params: { query } })
    return { list: data && (data.catalogs ?? []), next: data?.next_page_token, status: response.status }
  }
  if (searching.value) {
    // In a pattern, these two stand for any sign.
    const table_name_pattern = `%${searching.value.replace(/[\\%_]/g, '\\$&')}%`
    const { data, response } = await compatible.GET('/api/2.1/unity-catalog/table-summaries', { params: { query: { ...query, catalog_name, table_name_pattern } } })
    return { list: data && (data.tables ?? []), next: data?.next_page_token, status: response.status }
  }
  if (!schema_name) {
    const { data, response } = await compatible.GET('/api/2.1/unity-catalog/schemas', { params: { query: { ...query, catalog_name } } })
    return { list: data && (data.schemas ?? []), next: data?.next_page_token, status: response.status }
  }
  const { data, response } = await compatible.GET('/api/2.1/unity-catalog/tables', { params: { query: { ...query, catalog_name, schema_name, omit_columns: true, omit_properties: true } } })
  return { list: data && (data.tables ?? []), next: data?.next_page_token, status: response.status }
}

let latest = 0
async function load() {
  const mine = ++latest
  const above = key.value
  entries.value = problem.value = undefined
  start.value = 0
  const found: Entry[] = []
  let token: string | undefined
  try {
    // All of them, because they are sorted here. More than this nobody pages through.
    for (let pages = 0; pages < 50; pages++) {
      const { list, next, status } = await page(token)
      if (mine !== latest) return
      if (!list) {
        problem.value = status === 404 ? 'missing' : status === 503 ? 'off' : 'failed'
        return
      }
      for (const one of list) {
        const full = one.full_name || [above, one.name].filter(Boolean).join('.')
        found.push({ full, name: searching.value ? full.split('.').slice(1).join('.') : one.name ?? '', comment: one.comment ?? '' })
      }
      if (!next || next === token) break
      token = next
    }
    entries.value = found.sort((a, b) => collator.value.compare(a.name, b.name))
  } catch {
    if (mine === latest) problem.value = 'failed'
  }
}
onMounted(load)
watch(key, () => {
  wanted.value = ''
  void load()
})
watch(searching, (_, __, cleanup) => {
  const soon = setTimeout(load, 300)
  cleanup(() => clearTimeout(soon))
})
const shown = computed(() => (entries.value ?? []).slice(start.value, start.value + size))
const empty = computed(() => (searching.value ? 'catalog.notFound' : (['catalog.noCatalogs', 'catalog.noSchemas', 'catalog.noTables'] as const)[place.value.length]!))
</script>

<template>
  <PageHeader :title="t('nav.catalog')" />
  <nav :aria-label="t('catalog.place')" class="mb-4">
    <ol class="flex flex-wrap items-center gap-x-2 wrap-anywhere">
      <li v-for="(crumb, i) in [{ name: t('catalog.all'), full: '' }, ...crumbs]" :key="crumb.full" class="flex min-h-11 items-center gap-2">
        <span v-if="i" aria-hidden="true" class="text-muted">/</span>
        <RouterLink :to="to(crumb.full)" :aria-current="crumb.full === key ? 'page' : undefined" class="font-bold underline underline-offset-4 aria-[current=page]:no-underline"><bdi>{{ crumb.name }}</bdi></RouterLink>
      </li>
    </ol>
  </nav>
  <div v-if="place.length === 1 && !problem" class="mb-4 max-w-md">
    <FormField :label="t('catalog.find')"><TextInput v-model="wanted" type="search" dir="auto" autocomplete="off" /></FormField>
  </div>
  <EmptyState v-if="problem === 'missing'" :title="t('catalog.missing')" :text="t('catalog.missingText')" />
  <EmptyState v-else-if="problem === 'off'" :title="t('catalog.off')" :text="t('catalog.offText')"><AppButton @click="load">{{ t('error.retry') }}</AppButton></EmptyState>
  <EmptyState v-else-if="problem" :title="t('error.title')" :text="t('error.text')"><AppButton @click="load">{{ t('error.retry') }}</AppButton></EmptyState>
  <LoadingSpinner v-else-if="!entries" />
  <EmptyState v-else-if="!shown.length" quiet :title="t(empty)" :text="searching ? undefined : t('catalog.emptyText')" />
  <template v-else>
    <ul>
      <li v-for="entry in shown" :key="entry.full" class="flex items-center gap-3 border-t border-hair py-2 wrap-anywhere">
        <AppIcon :name="entry.full.split('.').length === 3 ? 'table' : 'folder'" class="text-muted" />
        <div class="min-w-0 grow">
          <RouterLink :to="to(entry.full)" class="inline-block py-1 font-bold underline-offset-4 hover:underline"><bdi>{{ entry.name }}</bdi></RouterLink>
          <p v-if="entry.comment" dir="auto" class="line-clamp-2 text-sm text-muted">{{ entry.comment }}</p>
        </div>
      </li>
    </ul>
    <AppPager v-model:start="start" :total="entries.length" :size="size" />
  </template>
  <TableDialog v-if="opened" :key="opened" :name="opened" @close="router.push(to(key))" />
</template>
