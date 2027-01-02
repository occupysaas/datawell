<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { compatible } from '../api/client'
import AppButton from '../ui/AppButton.vue'

const props = defineProps<{ id: number }>()
const router = useRouter()
const { t } = useI18n()
const busy = ref(false)
const failed = ref(false)
async function start() {
  busy.value = true
  failed.value = false
  try {
    const { data } = await compatible.POST('/api/2.2/jobs/run-now', { body: { job_id: props.id } })
    if (!data?.run_id) throw Error()
    await router.push(`/jobs/${props.id}/runs/${data.run_id}`)
  } catch {
    failed.value = true
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AppButton :busy="busy" :disabled="busy" @click="start">{{ t('jobs.start') }}</AppButton>
  <p v-if="failed" role="alert">{{ t('error.title') }}</p>
</template>
