<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, type Schemas } from '../api/client'
import { focusError } from '../app/focus'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import FormField from '../ui/FormField.vue'
import TextArea from '../ui/TextArea.vue'
import TextInput from '../ui/TextInput.vue'
import type { Chart } from './chart'

// The name and description of a query: for a new one, for a copy, or to change them.
const { from, copy, text, warehouse, chart } = defineProps<{ from?: Schemas['SavedQuery']; copy?: boolean; text: string; warehouse: string; chart?: Chart }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ saved: [query: Schemas['SavedQuery']] }>()
const { t } = useI18n()
const before = { name: from && !copy ? from.name : '', description: from?.description ?? '' }
const name = ref(before.name)
const description = ref(before.description)
const nameError = ref(false)
const failed = ref('')
const busy = ref(false)
const dirty = computed(() => name.value !== before.name || description.value !== before.description)

async function save() {
  if (busy.value) return
  const wanted = name.value.trim()
  nameError.value = !wanted || [...wanted].length > 255
  failed.value = ''
  if (nameError.value) return focusError('#query')
  busy.value = true
  try {
    // Changing the name leaves the text as it was saved. What was typed since stays unsaved.
    const { data, response } = from && !copy
      ? await api.PUT('/datawell/1/query/{queryId}', { params: { path: { queryId: from.id } }, body: { name: wanted, description: description.value, text: from.text, warehouseId: from.warehouseId, version: from.version, chart: from.chart } })
      : await api.POST('/datawell/1/query', { body: { name: wanted, description: description.value, text, warehouseId: warehouse, chart, copyOf: from && { id: from.id, version: from.version } } })
    if (data) emit('saved', data)
    else failed.value = response.status === 409 ? 'sql.conflict' : response.status === 403 || response.status === 404 ? 'notebooks.refused' : 'error.save'
  } catch {
    failed.value = 'error.save'
  }
  busy.value = false
}
</script>

<template>
  <AppDialog v-model:open="open" :title="t(!from ? 'sql.save' : copy ? 'sql.copy' : 'sql.details')" :dirty="dirty">
    <form id="query" novalidate @submit.prevent="save">
      <FormField :label="t('field.name')" :error="nameError ? t('groups.nameWrong') : ''"><TextInput v-model="name" dir="auto" autocomplete="off" /></FormField>
      <FormField :label="t('catalog.comment')"><TextArea v-model="description" /></FormField>
      <p v-if="!from || copy" class="text-muted">{{ t('sql.private') }}</p>
      <p role="alert" class="font-bold text-accent">{{ failed ? t(failed) : '' }}</p>
    </form>
    <template #footer="{ close }">
      <AppButton @click="close">{{ t('action.cancel') }}</AppButton>
      <AppButton type="submit" form="query" variant="primary" :busy="busy">{{ t('action.save') }}</AppButton>
    </template>
  </AppDialog>
</template>
