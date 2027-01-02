<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, compatible } from '../api/client'
import { focusError } from '../app/focus'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import FormField from '../ui/FormField.vue'
import TextArea from '../ui/TextArea.vue'
import TextInput from '../ui/TextInput.vue'
import { keyName, tooShort, valueProblem } from './names'

// Adds a secret, or replaces the value of `secret`. Nobody sees the old value.
// `done` shows what is saved now. Until then this form stays, so that nobody works with
// what was there before.
const props = defineProps<{ scope: string; secret?: string; done: () => Promise<void> }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const name = ref(props.secret ?? '')
const value = ref('')
const nameError = ref('')
const valueError = ref('')
const failed = ref('')
const busy = ref(false)

async function save() {
  if (busy.value) return
  const key = name.value.trim()
  failed.value = ''
  nameError.value = keyName.test(key) ? '' : 'secrets.nameWrong'
  valueError.value = valueProblem(value.value)
  if (nameError.value || valueError.value) return focusError('#secret')
  busy.value = true
  try {
    const { response } = props.secret
      ? await compatible.POST('/api/2.0/secrets/put', { body: { scope: props.scope, key, string_value: value.value } })
      : await api.POST('/datawell/1/secrets/secret', { body: { scope: props.scope, key, value: value.value } })
    if (response.ok) return await props.done()
    if (response.status === 409) {
      nameError.value = 'secrets.taken'
      void focusError('#secret')
    } else failed.value = response.status === 503 ? 'secrets.noKey' : response.status === 403 || response.status === 404 ? 'notebooks.refused' : 'error.save'
  } catch {
    failed.value = 'error.save'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AppDialog :open="true" :busy="busy" :title="t(secret ? 'secrets.replace' : 'secrets.add')" :dirty="!!value || !secret && !!name" @update:open="emit('close')">
    <form id="secret" novalidate @submit.prevent="save">
      <p v-if="secret" class="mb-4 font-bold wrap-anywhere"><bdi>{{ secret }}</bdi></p>
      <FormField v-else :label="t('field.name')" :error="nameError ? t(nameError, { signs: '. _ -' }) : ''"><TextInput v-model="name" :readonly="busy" dir="ltr" autocomplete="off" /></FormField>
      <FormField :label="t('secrets.value')" :hint="t('secrets.valueHint')" :error="valueError ? t(valueError) : ''"><TextArea v-model="value" secret :readonly="busy" /></FormField>
      <p role="status">{{ tooShort(value) ? t('secrets.short') : '' }}</p>
      <p role="alert" class="font-bold text-accent">{{ failed ? t(failed) : '' }}</p>
    </form>
    <template #footer="{ close }">
      <AppButton @click="close">{{ t('action.cancel') }}</AppButton>
      <AppButton type="submit" form="secret" variant="primary" :busy="busy">{{ t('action.save') }}</AppButton>
    </template>
  </AppDialog>
</template>
