<script setup lang="ts">
import { computed, nextTick, ref, useTemplateRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { compatible, type CompatibleSchemas } from '../api/client'
import { useDates } from '../app/dates'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import EmptyState from '../ui/EmptyState.vue'
import FormActions from '../ui/FormActions.vue'
import FormField from '../ui/FormField.vue'
import FormRow from '../ui/FormRow.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import SelectInput from '../ui/SelectInput.vue'
import TextInput from '../ui/TextInput.vue'

// The tokens of a service account. It can't sign in, so administrators make them.
const props = defineProps<{ account: CompatibleSchemas['IamServicePrincipal'] }>()
const open = defineModel<boolean>('open', { required: true })
const PATH = '/api/2.0/token-management/tokens'
const DAY = 24 * 3600
const { t } = useI18n()
const { formatDay } = useDates()
const list = ref<CompatibleSchemas['SettingsTokenInfo'][]>()
const failed = ref(false)
const actionFailed = ref(false)
const busy = ref<string>()
const name = ref('')
const nameError = ref(false)
const days = ref('90')
const lives = computed(() => [...['30', '90', '365'].map((value) => ({ value, label: t('services.days', { days: value }) })), { value: '0', label: t('services.never') }])
const created = ref('')
const result = useTemplateRef<HTMLElement>('result')

async function load() {
  failed.value = false
  let found
  try {
    found = (await compatible.GET(PATH)).data
  } catch {
    // Handled below, like an answer without data.
  }
  failed.value = !found
  if (found) list.value = (found.token_infos ?? []).filter((token) => String(token.owner_id) === props.account.id)
}
watch(open, (shown) => {
  if (!shown) return
  name.value = created.value = ''
  nameError.value = actionFailed.value = false
  void load()
}, { immediate: true })

async function create() {
  if (busy.value !== undefined) return
  const wanted = name.value.trim()
  nameError.value = !wanted || [...wanted].length > 100
  if (nameError.value) return
  busy.value = ''
  actionFailed.value = false
  try {
    const { data } = await compatible.POST('/api/2.0/token-management/on-behalf-of/tokens', {
      body: { application_id: props.account.applicationId ?? '', comment: wanted, lifetime_seconds: Number(days.value) * DAY },
    })
    if (data?.token_value) {
      created.value = data.token_value
      name.value = ''
      await load()
      await nextTick()
      result.value?.querySelector('input')?.select()
    } else actionFailed.value = true
  } catch {
    actionFailed.value = true
  }
  busy.value = undefined
}
async function remove(id: string) {
  if (busy.value !== undefined) return
  busy.value = id
  actionFailed.value = false
  try {
    const { response } = await compatible.DELETE(`${PATH}/{token_id}`, { params: { path: { token_id: id } } })
    if (response.ok || response.status === 404) await load()
    else actionFailed.value = true
  } catch {
    actionFailed.value = true
  }
  busy.value = undefined
}
const day = (millis?: number) => formatDay(new Date(millis ?? 0).toISOString())
</script>

<template>
  <AppDialog v-model:open="open" wide :title="account.displayName ?? ''" :dirty="name !== ''">
    <template #title><bdi class="tracking-normal normal-case">{{ account.displayName }}</bdi></template>
    <form novalidate @submit.prevent="create">
      <FormRow>
        <FormField :label="t('tokens.name')" :error="nameError ? t('tokens.nameError') : ''"><TextInput v-model="name" autocomplete="off" /></FormField>
        <FormField :label="t('services.ends')">
          <SelectInput v-model="days" :options="lives" />
        </FormField>
        <FormActions><AppButton type="submit" variant="primary" :busy="busy === ''" :disabled="!!busy">{{ t('tokens.create') }}</AppButton></FormActions>
      </FormRow>
    </form>
    <div v-if="created" ref="result" class="mb-4"><FormField :label="t('tokens.new')" :hint="t('tokens.newHint')"><TextInput :model-value="created" readonly dir="ltr" /></FormField></div>
    <p role="alert" class="font-bold text-accent">{{ actionFailed ? t('error.save') : '' }}</p>
    <EmptyState v-if="failed" :title="t('error.title')" :text="t('error.text')"><AppButton @click="load">{{ t('error.retry') }}</AppButton></EmptyState>
    <LoadingSpinner v-else-if="!list" />
    <EmptyState v-else-if="!list.length" quiet :title="t('tokens.empty')" />
    <ul v-else>
      <li v-for="token in list" :key="token.token_id" class="flex flex-wrap items-center gap-2 border-t border-hair py-2 wrap-anywhere">
        <div class="min-w-0 grow">
          <p :id="`service-token-${token.token_id}`" class="font-bold"><bdi>{{ token.comment }}</bdi></p>
          <p class="text-sm text-muted">{{ t('tokens.created', { date: day(token.creation_time) }) }} · {{ (token.expiry_time ?? -1) < 0 ? t('services.noEnd') : t('services.until', { date: day(token.expiry_time) }) }}</p>
        </div>
        <AppButton variant="danger" :busy="busy === token.token_id" :disabled="busy !== undefined && busy !== token.token_id" :aria-describedby="`service-token-${token.token_id}`" @click="remove(token.token_id ?? '')">{{ t('action.delete') }}</AppButton>
      </li>
    </ul>
  </AppDialog>
</template>
