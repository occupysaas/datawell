<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, compatible } from '../api/client'
import { warehouses } from '../sql/statement'
import FormField from '../ui/FormField.vue'
import SearchInput from '../ui/SearchInput.vue'
import SelectInput from '../ui/SelectInput.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import type { Choice, Search } from '../ui/search'
import type { Task } from './edit'

const props = defineProps<{ task: Task; label?: string }>()
const { t } = useI18n()
const original = props.task
const kind = ref(original.sql_task?.query ? 'query' : original.sql_task ? 'sql' : original.spark_python_task ? 'python' : 'notebook')
const value = ref(original.notebook_task?.notebook_path ?? original.spark_python_task?.python_file ?? original.sql_task?.file?.path ?? original.sql_task?.query?.query_id ?? '')
const initial = { kind: kind.value, value: value.value }
const selected = ref(value.value ? [{ value: value.value, label: props.label || value.value }] : [])
const keys: Record<string, string> = { notebook: 'edit.notebook', python: 'edit.python', sql: 'edit.sql', query: 'edit.query' }
const options = computed(() => Object.entries(keys).map(([value, key]) => ({ value, label: t(key) })))
const places = ref<Choice[]>()
const warehouse = ref(original.sql_task?.warehouse_id ?? '')
const sql = computed(() => ['query','sql'].includes(kind.value))
watch(sql, async needed => {
  if (!needed || places.value?.length) return
  places.value = undefined
  try {
    places.value = (await warehouses()).map(w => ({ value: w.id, label: w.name }))
    if (!warehouse.value) warehouse.value = places.value[0]!.value
  } catch {
    places.value = []
  }
}, { immediate: true })

const search: Search = async (query, signal) => {
  if (kind.value === 'query') {
    const lists = await Promise.all((['mine','shared'] as const).map(async scope => {
      const { data } = await api.GET('/datawell/1/query', { signal, params: { query: { scope, query, startAt: 0, maxResults: 20 } } })
      if (!data) throw Error()
      return data
    }))
    return { options: lists.flatMap(l => l.values.map(q => ({ value: q.id, label: q.name }))), more: lists.some(l => l.total > 20) }
  }
  const folders = ['/']
  const matches = new Set<string>()
  const add = (path: string, folder: boolean, file: boolean) => {
    if (folder) folders.push(path)
    else if (path.toLowerCase().includes(query.toLowerCase()) && (kind.value === 'notebook' ? !file : file && path.toLowerCase().endsWith(kind.value === 'sql' ? '.sql' : '.py'))) matches.add(path)
  }
  const shared = await api.GET('/datawell/1/workspace/shared', { signal })
  if (!shared.data) throw Error()
  for (const o of shared.data.objects ?? []) add(o.path, o.kind === 'directories', o.kind === 'files')
  const visited = new Set<string>()
  for (const path of folders) {
    if (visited.has(path)) continue
    visited.add(path)
    const { data, response } = await compatible.GET('/api/2.0/workspace/list', { signal, params: { query: { path } } })
    if (!data && response.status !== 403) throw Error()
    for (const o of data?.objects ?? []) if (o.path) add(o.path, o.object_type === 'DIRECTORY', o.object_type === 'FILE')
    if (matches.size > 20) break
  }
  return { options: [...matches].slice(0,20).map(value => ({ value, label: value })), more: matches.size > 20 }
}

function apply(task: Task) {
  if (!value.value || (sql.value && !warehouse.value)) return false
  const { notebook_task, spark_python_task, sql_task } = original
  if (initial.kind === kind.value && initial.value === value.value && (!sql.value || warehouse.value === sql_task?.warehouse_id)) return true
  delete task.notebook_task
  delete task.spark_python_task
  delete task.sql_task
  if (kind.value === 'notebook') task.notebook_task = { ...notebook_task, notebook_path: value.value }
  else if (kind.value === 'python') task.spark_python_task = { ...spark_python_task, python_file: value.value }
  else {
    const { query, file, ...rest } = sql_task ?? {}
    task.sql_task = { ...rest, warehouse_id: warehouse.value }
    if (kind.value === 'sql') task.sql_task.file = { ...file, path: value.value }
    else task.sql_task.query = { ...query, query_id: value.value }
  }
  return true
}
defineExpose({ apply })
</script>

<template>
  <FormField :label="t('edit.what')"><SelectInput v-model="kind" :options="options" @update:model-value="value = ''; selected = []" /></FormField>
  <FormField :label="t(keys[kind]!)"><SearchInput :key="kind" v-model="value" :options="selected" :search="search" /></FormField>
  <template v-if="sql">
    <LoadingSpinner v-if="!places" />
    <p v-else-if="!places.length" role="alert">{{ t('catalog.noSql') }}</p>
    <FormField v-else :label="t('sql.warehouse')"><SelectInput v-model="warehouse" :options="places" /></FormField>
  </template>
</template>
