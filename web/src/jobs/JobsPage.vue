<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { api, type Schemas } from '../api/client'
import { useDates } from '../app/dates'
import AppPager from '../ui/AppPager.vue'
import FormField from '../ui/FormField.vue'
import TextInput from '../ui/TextInput.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import PageHeader from '../ui/PageHeader.vue'
import EditJob from './EditJob.vue'
import AppButton from '../ui/AppButton.vue'
import JobDialog from './JobDialog.vue'
import StartJob from './StartJob.vue'
import { state, starts } from './jobs'

const { t } = useI18n()
const { formatTime } = useDates()
const route = useRoute()
const making = ref(false)
const wanted = ref('')
const name = ref('')
const start = ref(0)
const page = ref<Schemas['JobList']>()
const failed = ref(false)
let latest = 0
async function load() {
  const mine = ++latest
  page.value = undefined
  failed.value = false
  try {
    const { data } = await api.GET('/datawell/1/jobs', { params: { query: { start: start.value, name: name.value } } })
    if (!data) throw Error()
    if (mine === latest) page.value = data
  } catch {
    if (mine === latest) failed.value = true
  }
}
watch(wanted, (value, _, cleanup) => {
  const soon = setTimeout(() => {
    name.value = value.trim()
    start.value = 0
  }, 300)
  cleanup(() => clearTimeout(soon))
})
watch([name, start], load, { immediate: true })
</script>

<template>
  <PageHeader :title="t('nav.jobs')">
    <AppButton @click="making = true">{{ t('edit.new') }}</AppButton>
  </PageHeader>
  <EditJob v-if="making" @close="making = false" @saved="making = false; load()" />
  <div class="mb-4 max-w-md">
    <FormField :label="t('jobs.find')"><TextInput v-model="wanted" type="search" dir="auto" /></FormField>
  </div>
  <p v-if="failed" role="alert">{{ t('error.title') }}</p>
  <LoadingSpinner v-else-if="!page" />
  <template v-else>
    <p v-if="!page.jobs.length">{{ t('jobs.empty') }}</p>
    <ul>
      <li v-for="job in page.jobs" :key="job.job_id" class="flex flex-wrap items-center gap-3 border-t border-hair py-3 wrap-anywhere">
        <div class="min-w-0 grow">
          <RouterLink :to="'/jobs/' + job.job_id" class="font-bold hover:underline"><bdi>{{ job.name }}</bdi></RouterLink>
          <p class="text-sm text-muted">{{ t('jobs.access') }} <bdi>{{ job.account }}</bdi></p>
          <p v-if="job.attention" class="text-accent">{{ state(job.attention, t) }}</p>
        </div>
        <div class="sm:w-64">
          <p>{{ t('jobs.next') }} · {{ job.paused ? t('jobs.paused') : job.next ? formatTime(job.next) : '—' }}</p>
          <p>{{ t('jobs.last') }} · <span :class="{ 'text-accent': job.last?.failed }">{{ job.last ? state(job.last.state, t) : '—' }}</span></p>
        </div>
        <div class="sm:w-28 sm:text-end"><StartJob v-if="starts(job.level)" :id="job.job_id" /></div>
      </li>
    </ul>
    <AppPager v-model:start="start" :total="page.total" :size="100" />
  </template>
  <JobDialog v-if="route.params.id" :key="String(route.params.id)" :id="Number(route.params.id)" @changed="load" />
</template>
