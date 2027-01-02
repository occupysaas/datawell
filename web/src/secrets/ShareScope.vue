<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, type Schemas } from '../api/client'
import { focusError } from '../app/focus'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import CheckBox from '../ui/CheckBox.vue'
import FormField from '../ui/FormField.vue'
import SelectInput from '../ui/SelectInput.vue'
import TextInput from '../ui/TextInput.vue'
import { levelNames } from './names'

// Gives a person, a service account or a group access to all secrets of a scope.
const props = defineProps<{ scope: string; done: () => Promise<void> }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const groups = ref<Schemas['SharingGroup'][]>([])
const choice = ref('')
const who = ref('')
const level = ref('READ')
const sure = ref(false)
const whoError = ref(false)
const failed = ref('')
const busy = ref(false)
const everyone = computed(() => groups.value.some((g) => g.everyone && g.name === choice.value))
const choices = computed(() => [
  { value: '', label: t('secrets.account') },
  ...groups.value.map((g) => ({ value: g.name, label: g.everyone ? t('share.everyone') : g.name })),
])
const levels = computed(() => Object.entries(levelNames).map(([value, key]) => ({ value, label: t(key) })))
onMounted(async () => {
  try {
    const { data } = await api.GET('/datawell/1/sharing/group')
    if (!data) throw Error()
    groups.value = data.values
  } catch {
    failed.value = 'error.connection'
  }
})

async function save() {
  if (busy.value || everyone.value && !sure.value) return
  failed.value = ''
  const principal = choice.value || who.value.trim()
  whoError.value = !principal
  if (whoError.value) return focusError('#share-scope')
  busy.value = true
  try {
    const { response } = await api.PUT('/datawell/1/secrets/access', { body: { scope: props.scope, principal, group: !!choice.value, level: level.value as 'READ' } })
    if (response.ok) return await props.done()
    if (response.status === 400 && !choice.value) {
      whoError.value = true
      void focusError('#share-scope')
    } else failed.value = response.status === 409 ? 'secrets.lockout' : response.status === 403 || response.status === 404 ? 'notebooks.refused' : 'error.save'
  } catch {
    failed.value = 'error.save'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AppDialog :open="true" :busy="busy" :title="t('share.title')" :dirty="!!who || !!choice" @update:open="emit('close')">
    <form id="share-scope" novalidate @submit.prevent="save">
      <p class="mb-4">{{ t('secrets.exposed') }}</p>
      <FormField :label="t('share.with')"><SelectInput v-model="choice" :options="choices" :disabled="busy" @update:model-value="sure = false" /></FormField>
      <FormField v-if="!choice" :label="t('secrets.who')" :error="whoError ? t('secrets.whoWrong') : ''"><TextInput v-model="who" :readonly="busy" dir="ltr" autocomplete="off" /></FormField>
      <FormField :label="t('catalog.right')"><SelectInput v-model="level" :options="levels" :disabled="busy" /></FormField>
      <CheckBox v-if="everyone" v-model="sure" :disabled="busy" :label="t('secrets.everyone')" />
      <p role="alert" class="font-bold text-accent">{{ failed ? t(failed) : '' }}</p>
    </form>
    <template #footer="{ close }">
      <AppButton @click="close">{{ t('action.cancel') }}</AppButton>
      <AppButton type="submit" form="share-scope" variant="primary" :busy="busy" :disabled="everyone && !sure">{{ t('share.title') }}</AppButton>
    </template>
  </AppDialog>
</template>
