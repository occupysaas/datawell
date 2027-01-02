<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { events, inWords } from './edit'
import JobAccess from './JobAccess.vue'
import JobSources from './JobSources.vue'
import EditJob from './EditJob.vue'
import ShareDialog from '../sql/ShareDialog.vue'
import { useSessionStore } from '../stores/session'
import FormRow from '../ui/FormRow.vue'
import FormField from '../ui/FormField.vue'
import FormActions from '../ui/FormActions.vue'
import TextInput from '../ui/TextInput.vue'
import { api, compatible, type Schemas, type CompatibleSchemas } from '../api/client'
import { useDates } from '../app/dates'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import AppPager from '../ui/AppPager.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import TabPanel from '../ui/TabPanel.vue'
import JobGraph from './JobGraph.vue'
import StartJob from './StartJob.vue'
import { duration, here, manages, nextTime, starts, state } from './jobs'

const props = defineProps<{ id: number }>()
const emit = defineEmits<{ changed: [] }>()
const { t, locale } = useI18n()
const { formatTime } = useDates()
const route = useRoute()
const router = useRouter()
const path = { id: props.id }
const tabs = computed(() => [{ key: 'runs', label: t('jobs.runs') }, { key: 'steps', label: t('jobs.steps') }, { key: 'settings', label: t('edit.settings') }, { key: 'access', label: t('catalog.access') }])
const job = ref<Schemas['JobDetails']>()
const page = ref<Schemas['JobRunList']>()
const start = ref(0)
const problem = ref('')
const notice = ref('')
const busy = ref(false)
const settings = computed(() => job.value?.settings as CompatibleSchemas['JobsJobSettings'] | undefined)
const timing = computed(() => settings.value?.schedule ?? settings.value?.trigger)
const paused = computed(() => timing.value?.pause_status === 'PAUSED')
const zone = computed(() => settings.value?.schedule?.timezone_id || here())
const steps = computed(() => (settings.value?.tasks ?? []).map(task => ({
  task_key: task.task_key, run_if: task.run_if, tries: [],
  label: job.value?.sources.find(s => s.task_key === task.task_key)?.label,
  depends_on: (task.depends_on ?? []).map(d => d.task_key),
})))

async function load() {
  job.value = undefined
  problem.value = ''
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
const session = useSessionStore()
const editing = ref(false)
const step = ref<string>()
const sharing = ref(false)
const deleting = ref(false)
const taking = ref(false)
const service = ref('')
const preview = ref<Schemas['JobDetails']>()
const warning = ref('')
const sameAccount = computed(() => service.value
  ? service.value === settings.value?.run_as?.service_principal_name
  : job.value?.decides && !job.value.service)
const other = computed(() => {
  const { name, tasks, parameters, schedule, trigger, timeout_seconds, run_as, email_notifications, ...rest } = settings.value ?? {}
  const fields = Object.keys(rest)
  for (const k of Object.keys(schedule ?? {})) if (!['timezone_id','quartz_cron_expression','pause_status'].includes(k)) fields.push('schedule.' + k)
  for (const k of Object.keys(trigger ?? {})) if (!['periodic','pause_status'].includes(k)) fields.push('trigger.' + k)
  for (const k of Object.keys(email_notifications ?? {})) if (!['on_failure','on_success','on_start','on_duration_warning_threshold_exceeded'].includes(k)) fields.push('email_notifications.' + k)
  for (const task of tasks ?? []) {
    for (const [k,v] of Object.entries(task)) {
      if (['task_key','depends_on','max_retries','timeout_seconds','existing_cluster_id','job_cluster_key','new_cluster'].includes(k)) continue
      if (!k.endsWith('_task')) fields.push(task.task_key + '.' + k)
      else for (const key of Object.keys(v)) if (!['notebook_path','python_file','warehouse_id','query','file'].includes(key)) fields.push(task.task_key + '.' + k + '.' + key)
      if (task.sql_task?.file?.source && k === 'sql_task') fields.push(task.task_key + '.sql_task.file.source')
    }
  }
  return fields.join(', ')
})
const compute = (s: CompatibleSchemas['JobsTask']) => s.sql_task?.warehouse_id || s.existing_cluster_id || s.job_cluster_key || (s.new_cluster ? JSON.stringify(s.new_cluster) : '')
function edit(key?: string) {
  if (busy.value) return // what is going on may still change the job
  step.value = key
  editing.value = true
}
function saved(data?: Schemas['JobDetails']) {
  job.value = data
  editing.value = taking.value = false
  service.value = ''
  notice.value = ''
  emit('changed')
}
async function confirmSource({ task_key, object_id, version }: Schemas['JobSource']) {
  busy.value = true
  try {
    const { data, response } = await api.POST('/datawell/1/jobs/{id}/confirm', { params: { path }, body: { task_key, object_id, version } })
    if (response.status === 409) {
      await load()
      notice.value = 'edit.again'
    } else if (data) saved(data)
    else throw Error()
  } catch {
    notice.value = 'error.save'
  } finally {
    busy.value = false
  }
}
async function review() {
  busy.value = taking.value = true
  preview.value = undefined
  warning.value = ''
  try {
    const query = service.value ? { service: service.value } : { take_over: true }
    const { data, error } = await api.GET('/datawell/1/jobs/{id}', { params: { path, query } })
    if (data && data.state !== job.value?.state) {
      // Someone changed what it does, and that isn't on the screen yet.
      taking.value = false
      await load()
      notice.value = 'jobs.conflict'
      return
    }
    preview.value = data
    if (!data) warning.value = error?.errorMessages?.join(' ') || t('error.title')
  } catch {
    warning.value = t('error.title')
  } finally {
    busy.value = false
  }
}
async function take() {
  if (!preview.value) return
  const { state, sources_state } = preview.value
  const set = service.value ? { run_as: { service_principal_name: service.value } } : {}
  busy.value = true
  try {
    const { data, response, error } = await api.PUT('/datawell/1/jobs/{id}', {
      params: { path }, body: { state, sources_state, take_over: true, set },
    })
    if (response.status === 409) {
      await review()
      warning.value = t('edit.again') + ' ' + warning.value
    } else if (data) saved(data)
    else warning.value = error?.errorMessages?.join(' ') || t('error.save')
  } catch {
    warning.value = t('error.save')
  } finally {
    busy.value = false
  }
}
async function remove() {
  busy.value = true
  try {
    const { response } = await compatible.POST('/api/2.2/jobs/delete', { body: { job_id: props.id } })
    if (!response.ok) throw Error()
    emit('changed')
    await router.push('/jobs')
  } catch {
    warning.value = t('error.save')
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
      <JobSources :job="job" :busy="busy" @confirm="confirmSource" />
      <div v-if="manages(job.level) && !job.decides" class="mb-4 flex flex-wrap items-center gap-2">
        <p class="grow">{{ t('edit.reason') }}</p>
        <AppButton :disabled="busy" @click="service = ''; review()">{{ t('edit.take') }}</AppButton>
      </div>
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
      <TabPanel tab="steps">
        <AppButton v-if="job.decides" :disabled="busy" @click="edit('')">{{ t('edit.add') }}</AppButton>
        <JobGraph :steps="steps" :editable="job.decides" :read-only="manages(job.level) && !job.decides" @edit="edit" />
      </TabPanel>
      <TabPanel tab="settings">
        <div class="grid min-w-0 grid-cols-1 gap-3 wrap-anywhere">
          <p>{{ t('edit.when') }} · {{ inWords(settings ?? {}, t, locale) }}</p>
          <p>{{ t('edit.failures') }} · {{ settings?.email_notifications?.on_failure?.join(', ') || '—' }}</p>
          <template v-for="event in events" :key="event"><p v-if="settings?.email_notifications?.[event]?.length">{{ state(event,t) }} · {{ settings.email_notifications[event]?.join(', ') }}</p></template>
          <p v-if="settings?.timeout_seconds">{{ t('edit.timeout') }} · {{ settings.timeout_seconds }}</p>
          <p v-if="settings?.parameters?.length">{{ t('jobs.parameters') }} <span v-for="p in settings?.parameters" :key="p.name"> · <bdi class="whitespace-pre-wrap">{{ p.name }} = {{ p.default }}</bdi></span></p>
          <template v-for="s in settings?.tasks" :key="s.task_key">
            <p v-if="s.max_retries || s.timeout_seconds || compute(s)"><bdi>{{ s.task_key }}</bdi>
              <template v-if="s.max_retries"> · {{ t('edit.retries') }} {{ s.max_retries }}</template>
              <template v-if="s.timeout_seconds"> · {{ t('edit.timeout') }} {{ s.timeout_seconds }}</template>
              <template v-if="compute(s)"> · {{ t('edit.compute') }} <bdi>{{ compute(s) }}</bdi></template></p>
          </template>
          <p v-if="other">{{ t('edit.other') }} · <bdi>{{ other }}</bdi></p>
          <div v-if="manages(job.level)" class="flex flex-wrap gap-2">
            <AppButton :disabled="busy" @click="edit()">{{ t('action.editSettings') }}</AppButton>
            <AppButton variant="danger" :disabled="busy" @click="warning = ''; deleting = true">{{ t('action.delete') }}</AppButton>
          </div>
          <FormRow v-if="session.administrator">
            <FormField :label="t('edit.service')"><TextInput v-model="service" dir="ltr" /></FormField>
            <FormActions><AppButton :disabled="busy || sameAccount" @click="review">{{ t('edit.take') }}</AppButton></FormActions>
          </FormRow>
        </div>
      </TabPanel>
      <TabPanel tab="access">
        <p class="mb-4">{{ t('edit.results') }}</p>
        <JobAccess v-if="!sharing" :id="id" />
        <AppButton v-if="manages(job.level)" @click="sharing = true">{{ t('share.title') }}</AppButton>
      </TabPanel>
      <EditJob v-if="editing" :job="job" :step="step" @close="editing = false" @saved="saved" @reload="editing = false; load()" />
      <ShareDialog v-if="sharing" v-model:open="sharing" :job="job" />
      <AppDialog v-if="deleting" :open="true" :busy="busy" :title="t('action.delete')" @update:open="deleting = false">
        <p class="wrap-anywhere">{{ job.name }} · {{ t('edit.erase') }}</p>
        <p role="alert">{{ warning }}</p>
        <AppButton variant="danger" :busy="busy" :disabled="busy" @click="remove">{{ t('action.delete') }}</AppButton>
      </AppDialog>
      <AppDialog v-if="taking" :open="true" :busy="busy" :title="t('edit.take')" @update:open="taking = false">
        <p role="alert">{{ warning }}</p>
        <LoadingSpinner v-if="busy" />
        <template v-else-if="preview">
          <p class="mb-4 wrap-anywhere">{{ t('edit.stops') }} <bdi>{{ service || session.user?.emailAddress }}</bdi></p>
          <JobSources :job="preview" preview />
          <AppButton variant="primary" @click="take">{{ t('edit.take') }}</AppButton>
        </template>
        <AppButton v-else @click="review">{{ t('error.retry') }}</AppButton>
      </AppDialog>

    </template>
  </AppDialog>
</template>
