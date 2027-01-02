<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { compatible } from '../api/client'
import { focusError } from '../app/focus'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import FormField from '../ui/FormField.vue'
import TextInput from '../ui/TextInput.vue'
import { scopeName } from './names'

const emit = defineEmits<{ close: []; made: [name: string] }>()
const { t } = useI18n()
const name = ref('')
const problem = ref('')
const failed = ref(false)
const busy = ref(false)

async function save() {
  if (busy.value) return
  const scope = name.value.trim()
  failed.value = false
  problem.value = scopeName.test(scope) ? '' : 'secrets.nameWrong'
  if (problem.value) return focusError('#scope')
  busy.value = true
  try {
    const { response, error } = await compatible.POST('/api/2.0/secrets/scopes/create', { body: { scope } })
    if (response.ok) return emit('made', scope)
    if ((error as { error_code?: string } | undefined)?.error_code === 'RESOURCE_ALREADY_EXISTS') {
      problem.value = 'secrets.taken'
      void focusError('#scope')
    } else failed.value = true
  } catch {
    failed.value = true
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AppDialog :open="true" :busy="busy" :title="t('secrets.newScope')" :dirty="!!name" @update:open="emit('close')">
    <form id="scope" novalidate @submit.prevent="save">
      <FormField :label="t('field.name')" :hint="t('secrets.private')" :error="problem ? t(problem, { signs: '. _ - @' }) : ''"><TextInput v-model="name" :readonly="busy" dir="ltr" autocomplete="off" /></FormField>
      <p role="alert" class="font-bold text-accent">{{ failed ? t('error.save') : '' }}</p>
    </form>
    <template #footer="{ close }">
      <AppButton @click="close">{{ t('action.cancel') }}</AppButton>
      <AppButton type="submit" form="scope" variant="primary" :busy="busy">{{ t('action.save') }}</AppButton>
    </template>
  </AppDialog>
</template>
