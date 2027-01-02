<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { api, compatible, type Schemas } from '../api/client'
import { useDates } from '../app/dates'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import PageHeader from '../ui/PageHeader.vue'
import { repairSteps } from './graph'
import JobGraph from './JobGraph.vue'
import { starts, state } from './jobs'

const route = useRoute()
const { t } = useI18n()
const { formatTime } = useDates()
const run = ref<Schemas['JobRunDetails']>()
const messages = ref<Schemas['RunMessage'][] | null>()
const problem = ref('')
const asking = ref(false)
const busy = ref(false)
const actionFailed = ref(false)
const repair = computed(() => run.value?.ended ? repairSteps(run.value.steps, run.value.state) : [])
const failed = computed(() => run.value?.steps.filter(s => ['FAILED','TIMEDOUT'].includes(s.tries.at(-1)?.state ?? ''))
  .sort((a,b) => Date.parse(a.tries.at(-1)!.ended!) - Date.parse(b.tries.at(-1)!.ended!))[0])

const refresh = ref(0)
watch([() => route.params.run, () => route.params.id, refresh], ([id, job], _, cleanup) => {
  const controller = new AbortController()
  const options = { params: { path: { id: Number(id) } }, signal: controller.signal }
  let timer: ReturnType<typeof setTimeout>
  let loading = false
  if (run.value?.run_id !== Number(id) || run.value?.job_id !== Number(job)) {
    run.value = messages.value = undefined
    asking.value = actionFailed.value = false
  }
  problem.value = ''
  async function load() {
    if (loading || document.hidden || controller.signal.aborted) return
    loading = true
    clearTimeout(timer)
    try {
      const { data, response } = await api.GET('/datawell/1/jobs/runs/{id}/details', options)
      if (controller.signal.aborted) return
      if (!data || data.job_id !== Number(job)) {
        if (!data && ![403,404].includes(response.status)) throw Error()
        run.value = undefined
        problem.value = 'jobs.missing'
        return
      }
      run.value = data
      problem.value = ''
      const sent = await api.GET('/datawell/1/jobs/runs/{id}/messages', options)
      if (!controller.signal.aborted) messages.value = sent.data?.messages ?? null
    } catch {
      if (!controller.signal.aborted) {
        problem.value = 'error.title'
        messages.value ??= null
      }
    } finally {
      loading = false
      if (!controller.signal.aborted && run.value && !run.value.ended && !document.hidden) timer = setTimeout(load, 4000)
    }
  }
  function visible() {
    if (!run.value?.ended) void load()
  }
  document.addEventListener('visibilitychange', visible)
  cleanup(() => {
    controller.abort()
    clearTimeout(timer)
    document.removeEventListener('visibilitychange', visible)
  })
  void load()
}, { immediate: true })

async function act(retry: boolean) {
  const { run_id, latest_repair } = run.value!
  busy.value = true
  actionFailed.value = false
  try {
    const result = retry
      ? await compatible.POST('/api/2.2/jobs/runs/repair', { body: { run_id, latest_repair_id: latest_repair, rerun_all_failed_tasks: true } })
      : await compatible.POST('/api/2.2/jobs/runs/cancel', { body: { run_id } })
    if (!result.response.ok) throw Error()
  } catch {
    actionFailed.value = true
  } finally {
    asking.value = busy.value = false
    refresh.value++
  }
}
</script>

<template>
  <PageHeader :title="run ? run.name + ' · #' + run.run_id : t('nav.jobs')" plain>
    <template v-if="run && starts(run.level)">
      <AppButton v-if="!run.ended" :busy="busy" :disabled="busy" @click="act(false)">{{ t('action.cancel') }}</AppButton>
      <AppButton v-else-if="repair.length" @click="asking = true">{{ t('jobs.repair') }}</AppButton>
    </template>
  </PageHeader>
  <p v-if="problem || actionFailed" role="alert">{{ t(problem || 'error.title') }}</p>
  <LoadingSpinner v-if="!run && !problem" />
  <div v-if="run" :key="run.run_id" class="grid grid-cols-1 gap-3 wrap-anywhere">
    <h2>{{ state(run.state, t) }}<template v-if="failed"> · <bdi class="tracking-normal normal-case">{{ failed.task_key }}</bdi></template></h2>
    <p v-if="failed" class="text-accent" dir="auto">{{ failed.tries.at(-1)?.message }}</p>
    <p v-if="run.message && run.message !== failed?.tries.at(-1)?.message" dir="auto">{{ run.message }}</p>
    <p><RouterLink class="underline" :to="'/jobs/' + run.job_id"><bdi>{{ run.name }}</bdi></RouterLink> · {{ formatTime(run.started) }} · {{ state(run.trigger, t) }} · {{ t('jobs.access') }} <bdi>{{ run.account }}</bdi></p>
    <JobGraph :steps="run.steps" :run="run.run_id" :ended="!!run.ended" />
    <h2>{{ t('jobs.parameters') }}</h2>
    <dl>
      <div v-for="p in run.parameters" :key="p.name" class="flex flex-wrap gap-3">
        <dt class="font-bold">{{ p.name }}</dt><dd dir="auto">{{ p.value }}</dd>
      </div>
    </dl>
    <h2>{{ t('jobs.messages') }}</h2>
    <LoadingSpinner v-if="messages === undefined" />
    <ul v-else-if="messages">
      <li v-for="(m,i) in messages" :key="i" class="border-t border-hair py-2">
        {{ formatTime(m.when) }} · {{ state(m.event.replace(/^jobs\./, ''), t) }} <bdi>{{ m.step }}</bdi> · <bdi>{{ m.address || m.destination }}</bdi> · {{ state(m.status, t) }}
      </li>
    </ul>
    <p v-else>{{ t('error.title') }}</p>
    <AppDialog v-model:open="asking" :busy="busy" :title="t('jobs.repair')">
      <p>{{ t('jobs.again') }}</p>
      <ul><li v-for="key in repair" :key="key" dir="auto">{{ key }}</li></ul>
      <template #footer><AppButton variant="primary" :busy="busy" :disabled="busy" @click="act(true)">{{ t('jobs.repair') }}</AppButton></template>
    </AppDialog>
  </div>
</template>
