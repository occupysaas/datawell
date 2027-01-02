<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { api, type Schemas, type CompatibleSchemas } from '../api/client'
import { useDates } from '../app/dates'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import AppPager from '../ui/AppPager.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import TabPanel from '../ui/TabPanel.vue'
import JobGraph from './JobGraph.vue'
import StartJob from './StartJob.vue'
import { duration, manages, nextTime, starts, state } from './jobs'

const props = defineProps<{ id: number }>()
const emit = defineEmits<{ changed: [] }>()
const { t, locale } = useI18n()
const { formatTime } = useDates()
const route = useRoute()
const router = useRouter()
const path = { id: props.id }
const tabs = computed(() => [{ key: 'runs', label: t('jobs.runs') }, { key: 'steps', label: t('jobs.steps') }])
const job = ref<Schemas['JobDetails']>()
const page = ref<Schemas['JobRunList']>()
const start = ref(0)
const problem = ref('')
const notice = ref('')
const busy = ref(false)
const settings = computed(() => job.value?.settings as CompatibleSchemas['JobsJobSettings'] | undefined)
const timing = computed(() => settings.value?.schedule ?? settings.value?.trigger)
const paused = computed(() => timing.value?.pause_status === 'PAUSED')
const zone = computed(() => settings.value?.schedule?.timezone_id || 'UTC')
const steps = computed(() => (settings.value?.tasks ?? []).map(task => ({
  task_key: task.task_key, run_if: task.run_if, tries: [],
  label: job.value?.sources.find(s => s.task_key === task.task_key)?.label,
  depends_on: (task.depends_on ?? []).map(d => d.task_key),
})))

async function load() {
  try {
    const { data, response } = await api.GET('/datawell/1/jobs/{id}', { params: { path } })
    job.value = data
    if (!data) problem.value = [403,404].includes(response.status) ? 'jobs.missing' : 'error.title'
  } catch {
    problem.value = 'error.title'
  }
}
onMounted(load)
watch(start, async (offset, _, cleanup) => {
  let stale = false
  cleanup(() => { stale = true })
  page.value = undefined
  try {
    const { data, response } = await api.GET('/datawell/1/jobs/{id}/runs', { params: { path, query: { start: offset } } })
    if (stale) return
    page.value = data
    if (!data) problem.value = [403,404].includes(response.status) ? 'jobs.missing' : 'error.title'
  } catch {
    if (!stale) problem.value = 'error.title'
  }
}, { immediate: true })

async function toggle() {
  if (!job.value) return
  busy.value = true
  notice.value = ''
  const key = settings.value?.schedule ? 'schedule' : 'trigger'
  const set = { [key]: { ...timing.value, pause_status: paused.value ? 'UNPAUSED' : 'PAUSED' } }
  try {
    const { data, response } = await api.PUT('/datawell/1/jobs/{id}', { params: { path }, body: { state: job.value.state, set } })
    if (response.status === 409) {
      await load()
      notice.value = 'jobs.conflict'
    } else if (data) job.value = data
    else throw Error()
    emit('changed')
  } catch {
    notice.value = 'error.title'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AppDialog large :open="true" :busy="busy" :title="job?.name || t('nav.jobs')" :tabs="job && !problem ? tabs : undefined"
    :tab="String(route.params.tab || 'runs')" @update:open="router.push('/jobs')" @update:tab="key => key && router.replace('/jobs/' + id + '/' + key)">
    <p v-if="problem" role="alert">{{ t(problem) }}</p>
    <LoadingSpinner v-else-if="!job" />
    <template v-else>
      <div class="mb-4 flex flex-wrap items-center gap-2 wrap-anywhere">
        <div class="grow">
          <p>{{ t('jobs.next') }} · {{ paused ? t('jobs.paused') : job.next ? nextTime(job.next, zone, locale) + ' (' + zone + ')' : '—' }}</p>
          <p class="text-muted">{{ t('jobs.access') }} <bdi>{{ job.account }}</bdi></p>
        </div>
        <StartJob v-if="starts(job.level)" :id="id" />
        <AppButton v-if="timing && manages(job.level)" :busy="busy" :disabled="busy" @click="toggle">{{ t(paused ? 'jobs.resume' : 'jobs.pause') }}</AppButton>
      </div>
      <p v-if="notice" role="status">{{ t(notice) }}</p>
      <TabPanel tab="runs">
        <LoadingSpinner v-if="!page" />
        <template v-else>
          <p v-if="!page.runs.length">{{ t('jobs.none') }}</p>
          <ul>
            <li v-for="run in page.runs" :key="run.run_id" class="flex flex-wrap gap-4 border-t border-hair py-3 wrap-anywhere">
              <RouterLink :to="`/jobs/${id}/runs/${run.run_id}`" class="grow font-bold underline">{{ formatTime(run.started) }} · #{{ run.run_id }}</RouterLink>
              {{ state(run.trigger, t) }}
              <span v-if="run.ended">{{ duration(run.started, run.ended, locale) }}</span>
              <span :class="{ 'text-accent': run.failed }">{{ state(run.state, t) }}<template v-if="run.failed"> · <bdi>{{ run.failed }}</bdi></template></span>
            </li>
          </ul>
          <AppPager v-model:start="start" :total="page.total" :size="100" />
        </template>
      </TabPanel>
      <TabPanel tab="steps"><JobGraph :steps="steps" /></TabPanel>
    </template>
  </AppDialog>
</template>
