<script setup lang="ts">
import { computed, onMounted, ref, useTemplateRef } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { api, compatible, type Schemas } from '../api/client'
import { useSessionStore } from '../stores/session'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import CheckBox from '../ui/CheckBox.vue'
import FormActions from '../ui/FormActions.vue'
import FormField from '../ui/FormField.vue'
import FormRow from '../ui/FormRow.vue'
import TextArea from '../ui/TextArea.vue'
import TextInput from '../ui/TextInput.vue'
import { state } from './jobs'
import SourceFields from './SourceFields.vue'
import WhenFields from './WhenFields.vue'
import { changes, choice, circular, events, replace, timing, type Settings, type Task } from './edit'

const props = defineProps<{ job?: Schemas['JobDetails']; notebook?: string; step?: string }>()
const emit = defineEmits<{ close: []; saved: [job?: Schemas['JobDetails']]; reload: [] }>()
const router = useRouter()
const { t } = useI18n()
const stateRead = props.job?.state
const old: Settings = props.job?.settings ?? {}
const tasks = old.tasks ?? []
const original = tasks.find(t => t.task_key === props.step)
const task = ref<Task>(original ? { ...original } : {
  task_key: props.job ? '' : 'first', notebook_task: props.notebook ? { notebook_path: props.notebook } : undefined,
})
const source = useTemplateRef('source')
const name = ref(props.job?.name ?? props.notebook?.split('/').at(-1) ?? '')
const when = ref(choice(old))
if (props.notebook) when.value.kind = 'daily' // from "Run on a schedule"
const messages = [...events, 'on_failure'] as const
const addresses = ref(Object.fromEntries(messages.map(k => [k, old.email_notifications?.[k]?.join(', ') ?? ''])))
if (!props.job) addresses.value.on_failure = useSessionStore().user?.emailAddress ?? ''
const parameters = ref((old.parameters ?? []).map(p => ({ ...p })))
const waiting = ref(original?.depends_on?.map(d => d.task_key) ?? [])
const retries = ref(String(original?.max_retries ?? 0))
const timeout = ref(String((props.step === undefined ? old : original)?.timeout_seconds ?? 0))
const cluster = ref(original?.existing_cluster_id ?? '')
const title = computed(() => !props.job ? 'edit.new' : props.step === undefined ? 'action.editSettings' : props.step ? 'edit.step' : 'edit.add')
const busy = ref(false)
const draft = computed(() => JSON.stringify([name.value, task.value.task_key, when.value, addresses.value, parameters.value, waiting.value, retries.value, timeout.value, cluster.value]))
const first = ref('')
onMounted(() => { first.value = draft.value })
const dirty = computed(() => !!source.value?.changed || draft.value !== first.value)
const conflict = ref(false)
const error = ref('')

async function save(remove = false) {
  if (busy.value || conflict.value) return
  const next = { ...old }
  error.value = ''
  if (props.step !== undefined || !props.job) {
    const edited = { ...task.value }
    if (!remove) {
      if (!source.value?.apply(edited)) return void (error.value = t('edit.choose'))
      if (tasks.some(s => s !== original && s.task_key === edited.task_key)) return void (error.value = t('edit.duplicate'))
      if (Number(retries.value) !== (original?.max_retries ?? 0)) edited.max_retries = Number(retries.value)
      if (Number(timeout.value) !== (original?.timeout_seconds ?? 0)) edited.timeout_seconds = Number(timeout.value)
      if (cluster.value && !source.value.sql) edited.existing_cluster_id = cluster.value
      else if (original?.existing_cluster_id) delete edited.existing_cluster_id
      if (waiting.value.length || original?.depends_on) edited.depends_on = waiting.value.map(task_key => original?.depends_on?.find(d => d.task_key === task_key) ?? { task_key })
    }
    next.tasks = replace(tasks, props.step ?? '', remove ? undefined : edited)
    if (circular(next.tasks)) return void (error.value = t('edit.circle'))
  }
  if (props.step === undefined) {
    if (!name.value.trim()) return void (error.value = t('edit.choose'))
    if (!props.job || name.value !== props.job.name) next.name = name.value
    delete next.trigger
    delete next.schedule
    Object.assign(next, timing(when.value, old))
    const emails = { ...old.email_notifications }
    for (const k of messages) {
      const text = addresses.value[k] ?? ''
      if (text === (emails[k]?.join(', ') ?? '')) continue
      const list = text.split(',').map(s => s.trim()).filter(Boolean)
      if (list.length) emails[k] = list
      else delete emails[k]
      if (Object.keys(emails).length) next.email_notifications = emails
      else delete next.email_notifications
    }
    if (props.job?.decides) {
      if (parameters.value.length) next.parameters = parameters.value
      else if (old.parameters?.length) delete next.parameters
      if (Number(timeout.value) !== (old.timeout_seconds ?? 0)) next.timeout_seconds = Number(timeout.value)
    }
  }
  busy.value = true
  try {
    if (!props.job) {
      const { data, error: reason } = await compatible.POST('/api/2.2/jobs/create', { body: next })
      if (!data?.job_id) error.value = reason?.message || t('error.save')
      else {
        emit('saved')
        await router.push('/jobs/' + data.job_id)
      }
    } else {
      const { data, response, error: reason } = await api.PUT('/datawell/1/jobs/{id}', {
        params: { path: { id: props.job.job_id } }, body: { state: stateRead!, ...changes(old, next) },
      })
      if (response.status === 409) conflict.value = true
      else if (data) emit('saved', data)
      else error.value = reason?.errorMessages?.join(' ') || t('error.save')
    }
  } catch {
    error.value = t('error.save')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AppDialog :open="true" :title="t(title)" :busy="busy" :dirty="dirty" @update:open="emit('close')">
    <form @submit.prevent="save()">
      <fieldset :disabled="busy" class="min-w-0">
        <FormRow>
          <FormField :label="t('field.name')">
            <TextInput v-if="step === undefined" v-model="name" required />
            <TextInput v-else v-model="task.task_key" required />
          </FormField>
          <SourceFields v-if="!job || step !== undefined" ref="source" :free="!original" :task="task" :label="job?.sources.find(s => s.task_key === step)?.label" />
        </FormRow>
        <template v-if="step === undefined">
          <WhenFields :when="when" :old="old" />
          <FormRow>
            <FormField :label="t('edit.failures')"><TextInput v-model="addresses.on_failure" dir="ltr" /></FormField>
            <template v-if="job">
              <FormField v-for="k in events" :key="k" :label="t('signIn.email') + ' · ' + state(k,t)"><TextInput v-model="addresses[k]" dir="ltr" /></FormField>
            </template>
          </FormRow>
          <template v-if="job?.decides">
            <FormRow v-for="(p,i) in parameters" :key="i">
              <FormField :label="t('field.name')"><TextInput v-model="p.name" required /></FormField>
              <FormField :label="t('edit.default')"><TextArea v-model="p.default" /></FormField>
              <FormActions><AppButton @click="parameters.splice(i,1)">{{ t('action.delete') }}</AppButton></FormActions>
            </FormRow>
            <AppButton @click="parameters.push({ name:'', default:'' })">{{ t('edit.parameter') }}</AppButton>
          </template>
        </template>
        <template v-else>
          <p>{{ t('jobs.after') }}</p>
          <CheckBox v-for="{ task_key: key } in tasks.filter(s => s.task_key !== step)" :key="key" :label="key"
            :model-value="waiting.includes(key)" @update:model-value="on => waiting = on ? [...waiting,key] : waiting.filter(k => k !== key)" />
          <FormRow>
            <FormField :label="t('edit.retries')"><TextInput v-model="retries" inputmode="numeric" pattern="[0-9]+" required /></FormField>
            <FormField v-if="!original?.new_cluster && !original?.job_cluster_key && !source?.sql" :label="t('edit.cluster')"><TextInput v-model="cluster" /></FormField>
          </FormRow>
        </template>
        <p v-if="error" role="alert">{{ error }}</p>
        <p v-if="conflict" role="alert">{{ t('edit.conflict') }}</p>
        <FormRow>
          <FormField v-if="job?.decides" :label="t('edit.timeout')"><TextInput v-model="timeout" inputmode="numeric" pattern="[0-9]+" required /></FormField>
          <FormActions>
            <AppButton v-if="conflict" @click="emit('reload')">{{ t('edit.reload') }}</AppButton>
            <template v-else>
              <AppButton v-if="step && tasks.length > 1" variant="danger" @click="save(true)">{{ t('action.delete') }}</AppButton>
              <AppButton type="submit" variant="primary" :busy="busy">{{ t('action.save') }}</AppButton>
            </template>
          </FormActions>
        </FormRow>
      </fieldset>
    </form>
  </AppDialog>
</template>
