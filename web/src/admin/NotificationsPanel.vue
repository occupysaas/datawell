<script setup lang="ts">
import { onMounted, onUnmounted, ref, useTemplateRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, compatible, type Schemas } from '../api/client'
import { useDates } from '../app/dates'
import { catchFocus } from '../app/focus'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import AppPager from '../ui/AppPager.vue'
import EmptyState from '../ui/EmptyState.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import DestinationDialog from './DestinationDialog.vue'

// The places that messages about jobs go to.
type Destination = Schemas['Destination']
const { t } = useI18n()
const { formatTime } = useDates()
const size = 25
const kinds = { EMAIL: 'email.title', SLACK: 'destinations.slack', WEBHOOK: 'destinations.webhook' }
const top = useTemplateRef<HTMLElement>('top')
const start = ref(0)
const page = ref<Schemas['DestinationsPage']>()
const failed = ref(false)
const chosen = ref<Destination>()
const editing = ref(false)
const deleting = ref(false)
const actionFailed = ref(false)
const testFailed = ref('')
const busy = ref('')
const removing = ref(false)
/** Counts the forms, so that each one starts empty. */
const form = ref(0)
const refreshing = ref(false)
let latest = 0
let timer: ReturnType<typeof setTimeout> | undefined
/** How often the list looked again since the last test. */
let looks = 0
/** How many times in a row looking again failed. */
let misses = 0

async function load(quiet = false) {
  clearTimeout(timer)
  const mine = ++latest
  if (!quiet) failed.value = false
  let data
  try {
    data = (await api.GET('/datawell/1/notification-destination', { params: { query: { startAt: start.value, maxResults: size } } })).data
  } catch {
    // Handled below, like an answer without data.
  }
  if (mine !== latest) return
  misses = data ? 0 : misses + 1
  failed.value = !data && (!quiet || misses > 2)
  // While something waits, the list looks for the result by itself.
  if (!failed.value && (!data || data.values.some((d) => d.last?.waiting))) timer = setTimeout(() => load(true), looks++ < 20 ? 2000 : 15_000)
  if (!data) return
  // The last destination on a page can be gone.
  if (!data.values.length && start.value) return void (start.value = Math.max(0, start.value - size))
  page.value = data
}
onMounted(() => load())
onUnmounted(() => {
  latest++
  clearTimeout(timer)
})
watch(start, () => load())

function edit(destination?: Destination) {
  chosen.value = destination
  form.value++
  editing.value = true
}
async function saved() {
  editing.value = false
  void catchFocus(() => top.value?.querySelector('button'))
  refreshing.value = true
  await load()
  refreshing.value = false
}
function askDelete(destination: Destination) {
  chosen.value = destination
  actionFailed.value = false
  deleting.value = true
}
async function remove() {
  const target = chosen.value
  if (removing.value || !target) return
  removing.value = true
  actionFailed.value = false
  try {
    const { response } = await compatible.DELETE('/api/2.0/notification-destinations/{id}', { params: { path: { id: target.id } } })
    // 404: someone else deleted it, which is just as good.
    if (response.ok || response.status === 404) {
      await load()
      // Meanwhile the dialog can be about another destination.
      if (chosen.value === target) {
        deleting.value = false
        void catchFocus(() => top.value?.querySelector('button'))
      }
    } else actionFailed.value = chosen.value === target
  } catch {
    actionFailed.value = chosen.value === target
  }
  removing.value = false
}

async function test(destination: Destination) {
  if (busy.value) return
  busy.value = destination.id
  testFailed.value = ''
  try {
    const { response } = await api.POST('/datawell/1/notification-destination/{destinationId}/test', { params: { path: { destinationId: destination.id } } })
    looks = 0
    if (response.ok) await load(true)
    else testFailed.value = destination.id
  } catch {
    testFailed.value = destination.id
  }
  busy.value = ''
}
</script>

<template>
  <div ref="top" class="mb-4">
    <p class="mb-4 max-w-prose text-muted">{{ t('destinations.about') }}</p>
    <AppButton variant="primary" :disabled="!page" @click="edit()">{{ t('destinations.add') }}</AppButton>
  </div>
  <EmptyState v-if="failed" :title="t('error.title')" :text="t('error.text')"><AppButton @click="load()">{{ t('error.retry') }}</AppButton></EmptyState>
  <LoadingSpinner v-else-if="!page || refreshing" />
  <EmptyState v-else-if="!page.values.length" quiet :title="t('destinations.empty')" />
  <template v-else>
    <ul>
      <li v-for="d in page.values" :key="d.id" class="flex flex-wrap items-center gap-2 border-t border-hair py-3 wrap-anywhere">
        <div class="min-w-0 grow basis-64">
          <p :id="`destination-${d.id}`" class="font-bold"><bdi>{{ d.name }}</bdi></p>
          <p class="text-sm text-muted">{{ t(kinds[d.type]) }}<template v-if="d.addresses.length"> · <bdi dir="ltr">{{ d.addresses.slice(0, 3).join(', ') }}</bdi><template v-if="d.addresses.length > 3">{{ ' ' + t('destinations.more', { count: d.addresses.length - 3 }) }}</template></template></p>
          <div role="status" class="text-sm">
            <p v-if="!d.last" class="text-muted">{{ t('destinations.unused') }}</p>
            <p v-else-if="d.last.waiting" class="text-muted">{{ t('destinations.waiting') }}</p>
            <p v-else-if="!d.last.problem">{{ t('destinations.sent', { time: formatTime(d.last.at) }) }}</p>
            <p v-else class="font-bold text-accent">{{ t('destinations.failed', { time: formatTime(d.last.at) }) }}</p>
            <p v-if="d.last?.problem" lang="en" dir="ltr" class="text-start">{{ d.last.problem }}</p>
          </div>
          <p role="alert" class="text-sm font-bold text-accent">{{ testFailed === d.id ? t('error.connection') : '' }}</p>
        </div>
        <AppButton :busy="busy === d.id" :disabled="busy !== '' && busy !== d.id" :aria-describedby="`destination-${d.id}`" @click="test(d)">{{ t('destinations.test') }}</AppButton>
        <AppButton :aria-describedby="`destination-${d.id}`" @click="edit(d)">{{ t('destinations.edit') }}</AppButton>
        <AppButton variant="danger" :aria-describedby="`destination-${d.id}`" @click="askDelete(d)">{{ t('action.delete') }}</AppButton>
      </li>
    </ul>
    <AppPager v-model:start="start" :total="page.total" :size="size" />
  </template>
  <DestinationDialog v-if="form" :key="form" v-model:open="editing" :destination="chosen" :webhooks="page?.webhooks ?? false" @saved="saved" />
  <AppDialog v-model:open="deleting" :busy="removing" :title="t('destinations.deleteTitle')">
    <p class="mb-3 wrap-anywhere"><bdi class="font-bold">{{ chosen?.name }}</bdi></p>
    <p>{{ t('destinations.deleteText') }}</p>
    <p role="alert" class="font-bold text-accent">{{ actionFailed ? t('error.save') : '' }}</p>
    <template #footer="{ close }">
      <AppButton @click="close">{{ t('action.cancel') }}</AppButton>
      <AppButton variant="danger" :busy="removing" @click="remove">{{ t('action.delete') }}</AppButton>
    </template>
  </AppDialog>
</template>
