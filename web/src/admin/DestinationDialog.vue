<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { compatible, type CompatibleSchemas, type Schemas } from '../api/client'
import { focusError } from '../app/focus'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import FormField from '../ui/FormField.vue'
import SelectInput from '../ui/SelectInput.vue'
import TextArea from '../ui/TextArea.vue'
import TextInput from '../ui/TextInput.vue'

// Adds a place for messages about jobs, or changes one. The server never shows the
// address of a webhook again, so the form for a saved one starts without it.
const { destination, webhooks } = defineProps<{ destination?: Schemas['Destination']; webhooks: boolean }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ saved: [] }>()
const PATH = '/api/2.0/notification-destinations'
const { t } = useI18n()
const before = { name: destination?.name ?? '', kind: destination?.type ?? 'EMAIL', addresses: destination?.addresses.join('\n') ?? '' }
const name = ref(before.name)
const kind = ref<string>(before.kind)
const addresses = ref(before.addresses)
const url = ref('')
const username = ref('')
const password = ref('')
const nameError = ref(false)
const addressError = ref('')
const signInError = ref(false)
const failed = ref(false)
/** Why the server refused it, in English. */
const reason = ref('')
const busy = ref(false)
const kinds = computed(() => [
  { value: 'EMAIL', label: t('email.title') },
  { value: 'SLACK', label: t('destinations.slack') },
  { value: 'WEBHOOK', label: t('destinations.webhook') },
])
const dirty = computed(() => name.value !== before.name || kind.value !== before.kind || addresses.value !== before.addresses || !!(url.value || username.value || password.value))
// What was typed for one kind of webhook must never go to another, or stay around.
watch([kind, open], () => { url.value = username.value = password.value = '' })
/** Without the server's key only email works. */
const blocked = computed(() => kind.value !== 'EMAIL' && !webhooks)

function config(): CompatibleSchemas['SettingsConfig'] | undefined {
  if (kind.value === 'EMAIL') return { email: { addresses: addresses.value.split(/[\s,;]+/).filter(Boolean) } }
  const address = url.value.trim()
  // Nothing typed: what is saved stays.
  if (!address) return undefined
  if (kind.value === 'SLACK') return { slack: { url: address } }
  return { generic_webhook: { url: address, ...(username.value && { username: username.value, password: password.value }) } }
}

async function save() {
  if (busy.value || blocked.value) return
  const wanted = name.value.trim()
  const settings = config()
  const signIn = kind.value === 'WEBHOOK' && !!(username.value || password.value)
  nameError.value = !wanted || [...wanted].length > 255
  addressError.value = settings?.email ? (settings.email.addresses?.length ? '' : t('destinations.addressesWrong'))
    : !settings && (!destination || signIn) ? t(destination ? 'destinations.urlAgain' : 'destinations.urlWrong') : ''
  signInError.value = signIn && !(username.value && password.value)
  failed.value = false
  if (nameError.value || addressError.value || signInError.value) return focusError('#destination')
  busy.value = true
  reason.value = ''
  try {
    const body = { display_name: wanted, config: settings }
    const { response, error } = destination
      ? await compatible.PATCH(`${PATH}/{id}`, { params: { path: { id: destination.id } }, body })
      : await compatible.POST(PATH, { body })
    if (response.ok) emit('saved')
    else {
      failed.value = true
      reason.value = (error as { message?: string } | undefined)?.message ?? ''
    }
  } catch {
    failed.value = true
  }
  busy.value = false
}
</script>

<template>
  <AppDialog v-model:open="open" :title="t(destination ? 'destinations.edit' : 'destinations.add')" :dirty="dirty">
    <form id="destination" novalidate @submit.prevent="save">
      <FormField :label="t('field.name')" :error="nameError ? t('groups.nameWrong') : ''"><TextInput v-model="name" dir="auto" autocomplete="off" /></FormField>
      <FormField v-if="!destination" :label="t('catalog.type')" :error="blocked ? t('destinations.noKey') : ''"><SelectInput v-model="kind" :options="kinds" /></FormField>
      <FormField v-if="kind === 'EMAIL'" :label="t('destinations.addresses')" :hint="t('destinations.addressesHint')" :error="addressError"><TextArea v-model="addresses" /></FormField>
      <template v-else-if="!blocked">
        <FormField :label="t('destinations.url')" :hint="t(destination ? 'destinations.urlKept' : 'destinations.urlHint')" :error="addressError"><TextInput v-model="url" dir="ltr" autocomplete="off" /></FormField>
        <template v-if="kind === 'WEBHOOK'">
          <FormField :label="t('destinations.username')" :hint="t('destinations.usernameHint')"><TextInput v-model="username" dir="ltr" autocomplete="off" /></FormField>
          <FormField :label="t('signIn.password')" :error="signInError ? t('destinations.signInWrong') : ''"><TextInput v-model="password" type="password" dir="ltr" autocomplete="new-password" /></FormField>
        </template>
      </template>
      <p v-else-if="destination" class="font-bold text-accent">{{ t('destinations.noKey') }}</p>
      <div role="alert"><template v-if="failed">
        <p class="font-bold text-accent">{{ t(reason ? 'destinations.refused' : 'error.save') }}</p>
        <p v-if="reason" lang="en" dir="ltr" class="text-start">{{ reason }}</p>
      </template></div>
    </form>
    <template #footer="{ close }">
      <AppButton @click="close">{{ t('action.cancel') }}</AppButton>
      <AppButton type="submit" form="destination" variant="primary" :busy="busy" :disabled="blocked">{{ t('action.save') }}</AppButton>
    </template>
  </AppDialog>
</template>
