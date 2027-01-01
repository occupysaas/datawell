<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { compatible } from '../api/client'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import CodeEditor from '../ui/CodeEditor.vue'
import EmptyState from '../ui/EmptyState.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import { fromBase64 } from './notebook'

const props = defineProps<{ path: string }>()
defineEmits<{ close: [] }>()
const { t } = useI18n()
const text = ref<string>()
const problem = ref<'missing' | 'failed'>()

async function load() {
  problem.value = undefined
  try {
    const { data, response } = await compatible.GET('/api/2.0/workspace/export', { params: { query: { path: props.path, format: 'RAW' } } })
    if (data?.content === undefined) problem.value = response.status === 404 ? 'missing' : 'failed'
    else text.value = fromBase64(data.content)
  } catch {
    problem.value = 'failed'
  }
}
onMounted(load)
</script>

<template>
  <AppDialog open large :title="path" @update:open="$emit('close')">
    <template #title><bdi class="tracking-normal normal-case">{{ path.slice(path.lastIndexOf('/') + 1) }}</bdi></template>
    <EmptyState v-if="problem === 'missing'" :title="t('notebooks.missing')" :text="t('notebooks.missingText')" />
    <EmptyState v-else-if="problem" :title="t('error.title')" :text="t('error.text')"><AppButton @click="load">{{ t('error.retry') }}</AppButton></EmptyState>
    <LoadingSpinner v-else-if="text === undefined" />
    <CodeEditor v-else :model-value="text" :label="path" :language="path.endsWith('.sql') ? 'SQL' : 'PYTHON'" readonly />
  </AppDialog>
</template>
