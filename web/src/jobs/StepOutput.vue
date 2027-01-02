<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, type Schemas } from '../api/client'
import OutputList from '../notebooks/OutputList.vue'
import AppButton from '../ui/AppButton.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'

const props = defineProps<{ id: number; step: number }>()
const { t } = useI18n()
const cells = ref<Schemas['StepCell'][]>([])
const busy = ref(false)
const more = ref(false)
const failed = ref(false)
async function load() {
  busy.value = true
  try {
    const { data } = await api.GET('/datawell/1/jobs/runs/{id}/steps/{step}/outputs', {
      params: { path: { id: props.id, step: props.step }, query: { after: cells.value.at(-1)?.cell } },
    })
    if (!data) throw Error()
    cells.value.push(...data.cells)
    more.value = data.more
    failed.value = false
  } catch {
    failed.value = true
  } finally {
    busy.value = false
  }
}
onMounted(load)
</script>

<template>
  <OutputList v-for="cell in cells" :key="cell.cell" :outputs="cell.outputs" :label="t('jobs.output') + ' ' + cell.cell" />
  <LoadingSpinner v-if="busy" />
  <AppButton v-else-if="more || failed" @click="load">{{ t(failed ? 'error.retry' : 'jobs.more') }}</AppButton>
</template>
