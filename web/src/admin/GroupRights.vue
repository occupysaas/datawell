<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { compatible } from '../api/client'
import CheckBox from '../ui/CheckBox.vue'

// What the people in a group may do. A group with rights is a role.
const props = defineProps<{ group: number }>()
const PATH = '/api/2.0/preview/scim/v2/Groups/{id}'
const { t } = useI18n()
const rights = { 'workspace-access': 'rights.workspace', 'databricks-sql-access': 'rights.sql', 'allow-cluster-create': 'rights.compute' }
const has = ref<string[]>()
const everything = ref(false) // the administrators, whose rights can't be taken away
const busy = ref(false)
const failed = ref(false)
const params = { path: { id: String(props.group) } }

async function load() {
  try {
    const { data } = await compatible.GET(PATH, { params })
    everything.value = data?.displayName === 'admins'
    if (data) has.value = (data.entitlements ?? []).map((right) => right.value ?? '')
    failed.value = !data
  } catch {
    failed.value = true
  }
}
onMounted(load)

async function change(right: string, on: boolean) {
  if (busy.value) return
  busy.value = true
  let saved = false
  try {
    const { response } = await compatible.PATCH(PATH, { params, body: {
      schemas: ['urn:ietf:params:scim:api:messages:2.0:PatchOp'],
      Operations: [on ? { op: 'add', path: 'entitlements', value: [{ value: right }] } : { op: 'remove', path: `entitlements[value eq "${right}"]` }],
    } })
    saved = response.ok
  } catch {
    // Handled below, like an answer that isn't good.
  }
  await load() // also after a failure, so that the boxes show what is true
  failed.value ||= !saved
  busy.value = false
}
</script>

<template>
  <p v-if="everything" class="mb-4">{{ t('rights.everything') }}</p>
  <fieldset v-else class="mb-4" :aria-busy="busy || !has">
    <legend class="mb-2 font-bold">{{ t('rights.title') }}</legend>
    <CheckBox v-for="(label, right) in rights" :key="right" :model-value="has?.includes(right) ?? false" :label="t(label)" :disabled="busy || !has" @update:model-value="change(right, $event)" />
    <p role="alert" class="font-bold text-accent">{{ failed ? t('error.save') : '' }}</p>
  </fieldset>
</template>
