<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, compatible, type CompatibleSchemas, type Schemas } from '../api/client'
import { focusError } from '../app/focus'
import { useSessionStore } from '../stores/session'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import EmptyState from '../ui/EmptyState.vue'
import FormActions from '../ui/FormActions.vue'
import FormField from '../ui/FormField.vue'
import FormRow from '../ui/FormRow.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import SelectInput from '../ui/SelectInput.vue'
import TextInput from '../ui/TextInput.vue'

// Who may use a query. Each change counts at once.
type Level = NonNullable<CompatibleSchemas['IamPermission']['permission_level']>
type Who = Pick<CompatibleSchemas['IamAccessControlRequest'], 'user_name' | 'group_name' | 'service_principal_name'>
interface Entry { key: string; who: Who; name: string; email: string; level: Level }
const props = defineProps<{ query?: Schemas['SavedQuery']; job?: Schemas['JobDetails'] }>()
const open = defineModel<boolean>('open', { required: true })
const { t } = useI18n()
const session = useSessionStore()
const at = { request_object_type: props.job ? 'jobs' : 'queries', request_object_id: props.query?.id ?? String(props.job?.job_id) }
const PATH = '/api/2.0/permissions/{request_object_type}/{request_object_id}'
const names: Partial<Record<Level, string>> = { CAN_VIEW: 'share.read', CAN_MANAGE_RUN: 'jobs.start', IS_OWNER: 'catalog.owner', CAN_READ: 'share.read', CAN_RUN: 'share.use', CAN_EDIT: 'share.edit', CAN_MANAGE: 'share.manage' }
const levels = computed(() => (props.job ? ['CAN_VIEW','CAN_MANAGE_RUN','CAN_MANAGE'] as const : ['CAN_RUN', 'CAN_EDIT', 'CAN_MANAGE'] as const).map((value) => ({ value, label: t(names[value]!) })))

const list = ref<Entry[]>()
const groups = ref<Schemas['SharingGroup'][]>([])
const problem = ref(false)
const choice = ref('')
const email = ref('')
const level = ref<string>(props.job ? 'CAN_VIEW' : 'CAN_RUN')
const emailError = ref('')
const failed = ref('')
const message = ref('')
const busy = ref('')
const choices = computed(() => [
  { value: '', label: t('share.person') },
  ...groups.value.map((g) => ({ value: g.name, label: groupName(g.name) })),
])
const groupName = (name: string) => (groups.value.find((g) => g.name === name)?.everyone ? t('share.everyone') : name)

function show(answer: CompatibleSchemas['IamObjectPermissions']) {
  list.value = (answer.access_control_list ?? []).flatMap(({ user_name, group_name, service_principal_name, display_name, all_permissions }) => {
    const own = all_permissions?.find((p) => !p.inherited)?.permission_level
    if (!own) return [] // administrators, who can always manage it
    const who = { user_name, group_name, service_principal_name }
    return [{ key: JSON.stringify(who), who, name: group_name ? groupName(group_name) : display_name ?? user_name ?? '', email: user_name ?? '', level: own }]
  })
}
async function load() {
  problem.value = false
  list.value = undefined
  try {
    const [found, all] = await Promise.all([compatible.GET(PATH, { params: { path: at } }), api.GET('/datawell/1/sharing/group')])
    groups.value = all.data?.values ?? []
    if (found.data && all.data) show(found.data)
    else problem.value = true
  } catch {
    problem.value = true
  }
}
watch(open, (now) => { if (now) void load() }, { immediate: true })

const reasonFor = (status: number) => (status === 403 || status === 404 ? 'notebooks.refused' : 'error.save')
const asking = ref(false)
async function add(approved = false) {
  if (busy.value) return
  const user = email.value.trim()
  emailError.value = failed.value = message.value = ''
  if (!choice.value && !user) {
    emailError.value = 'share.emailWrong'
    return focusError('#share')
  }
  if (props.job && !approved && groups.value.some(g => g.everyone && g.name === choice.value)) {
    asking.value = true
    return
  }
  asking.value = false
  busy.value = 'add'
  const who: Who = choice.value ? { group_name: choice.value } : { user_name: user }
  try {
    const { data, response } = await compatible.PATCH(PATH, { params: { path: at }, body: { access_control_list: [{ ...who, permission_level: level.value as Level }] } })
    if (data) {
      show(data)
      message.value = t('share.done', { name: choice.value ? groupName(choice.value) : user })
      email.value = ''
    } else if (response.status === 400 && !choice.value) {
      emailError.value = 'share.emailWrong'
      void focusError('#share')
    } else failed.value = reasonFor(response.status)
  } catch {
    failed.value = 'error.save'
  }
  busy.value = ''
}
async function remove(entry: Entry) {
  if (busy.value) return
  busy.value = entry.key
  emailError.value = failed.value = message.value = ''
  try {
    const { user_name: userName, group_name: groupName, service_principal_name: servicePrincipalName } = entry.who
    const { response } = await api.DELETE('/datawell/1/sharing/{kind}/{objectId}', { params: { path: { kind: at.request_object_type, objectId: at.request_object_id }, query: { userName, groupName, servicePrincipalName } } })
    if (response.ok) {
      const now = await compatible.GET(PATH, { params: { path: at } })
      // The server keeps the owner, who can be someone else by now.
      if (now.data) show(now.data)
      if (!now.data) problem.value = true
      else if (list.value?.some(({ key }) => key === entry.key)) failed.value = 'notebooks.refused'
      else message.value = t('share.removed', { name: entry.name })
    } else failed.value = reasonFor(response.status)
  } catch {
    failed.value = 'error.save'
  }
  busy.value = ''
}
/** Whoever shares it stays able to, and so does the owner. */
const fixed = (entry: Entry) => !!props.job && entry.level === 'IS_OWNER' || !!entry.email && [session.user?.emailAddress, props.query?.owner].some((e) => e?.toLowerCase() === entry.email.toLowerCase())
</script>

<template>
  <AppDialog v-model:open="open" wide :title="t('share.title')" :dirty="!!email">
    <p class="mb-2 wrap-anywhere"><bdi class="font-bold">{{ query?.name ?? job?.name }}</bdi></p>
    <p class="mb-4 max-w-prose text-muted">{{ t(job ? 'edit.results' : 'share.about') }}</p>
    <EmptyState v-if="problem" :title="t('error.title')" :text="t('error.text')"><AppButton @click="load">{{ t('error.retry') }}</AppButton></EmptyState>
    <LoadingSpinner v-else-if="!list" />
    <template v-else>
      <form id="share" novalidate @submit.prevent="add()">
        <FormRow>
          <FormField :label="t('share.with')"><SelectInput v-model="choice" :options="choices" /></FormField>
          <FormField v-if="!choice" :label="t('signIn.email')" :error="emailError ? t(emailError) : ''"><TextInput v-model="email" type="email" dir="ltr" autocomplete="off" /></FormField>
          <FormField :label="t('catalog.right')"><SelectInput v-model="level" :options="levels" /></FormField>
          <FormActions><AppButton type="submit" variant="primary" :busy="busy === 'add'" :disabled="!!busy && busy !== 'add'">{{ t('share.title') }}</AppButton></FormActions>
        </FormRow>
      </form>
      <AppDialog v-if="asking" v-model:open="asking" :title="t('share.everyone')">
        <p>{{ t('edit.results') }}</p>
        <AppButton variant="primary" @click="add(true)">{{ t('share.title') }} · {{ t('share.everyone') }}</AppButton>
      </AppDialog>
      <p role="status" class="font-bold wrap-anywhere">{{ message }}</p>
      <p role="alert" class="font-bold text-accent">{{ failed ? t(failed) : '' }}</p>
      <ul>
        <li v-for="(entry, i) in list" :key="entry.key" class="flex flex-wrap items-center gap-2 border-t border-hair py-2 wrap-anywhere">
          <p class="min-w-0 grow"><span :id="`share-${i}`"><bdi class="font-bold">{{ entry.name }}</bdi><template v-if="entry.email && entry.email !== entry.name"> · <bdi>{{ entry.email }}</bdi></template></span><br><span class="text-sm text-muted">{{ names[entry.level] ? t(names[entry.level]!) : entry.level }}</span></p>
          <!-- One change at a time. A click that did nothing would look like one that worked. -->
          <AppButton v-if="!fixed(entry)" :busy="busy === entry.key" :disabled="!!busy && busy !== entry.key" :aria-describedby="`share-${i}`" @click="remove(entry)">{{ t('share.remove') }}</AppButton>
        </li>
      </ul>
    </template>
  </AppDialog>
</template>
