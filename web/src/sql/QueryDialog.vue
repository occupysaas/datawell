<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, compatible, type CompatibleSchemas, type Schemas } from '../api/client'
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

/** A new query, with the parameters of the one it was copied from. */
async function add(display_name: string) {
  let parameters: CompatibleSchemas['SqlQueryParameter'][] | undefined
  if (from?.hasParameters) {
    const original = await compatible.GET('/api/2.0/sql/queries/{id}', { params: { path: { id: from.id } } })
    if (!original.data) return original // A copy without them would be another query.
    parameters = original.data.parameters
    // If someone changed it since, these parameters may not belong to this text.
    const now = await api.GET('/datawell/1/query/{queryId}', { params: { path: { queryId: from.id } } })
    if (now.data?.version !== from.version) return { data: undefined, response: now.data ? new Response(null, { status: 409 }) : now.response }
  }
  const made = await compatible.POST('/api/2.0/sql/queries', {
    body: { query: { display_name, description: description.value, query_text: text, warehouse_id: warehouse, parameters } },
  })
  if (!made.data?.id) return made
  const params = { path: { queryId: made.data.id } }
  const saved = await api.GET('/datawell/1/query/{queryId}', { params })
  if (!chart || !saved.data) return saved
  // The compatible API has no field for a chart. Without it the query is saved all the same.
  const drawn = await api.PUT('/datawell/1/query/{queryId}', { params, body: { name: display_name, description: description.value, text, warehouseId: warehouse, version: saved.data.version, chart } }).catch(() => undefined)
  return drawn?.data ? drawn : saved
}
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
      : await add(wanted)
    if (data && 'version' in data) emit('saved', data)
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
