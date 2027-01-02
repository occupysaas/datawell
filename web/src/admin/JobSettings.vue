<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api/client'
import { focusError } from '../app/focus'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import EmptyState from '../ui/EmptyState.vue'
import FormField from '../ui/FormField.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import TextInput from '../ui/TextInput.vue'

// How long the runs of jobs are kept.
const { t, locale } = useI18n()
const path = '/datawell/1/job-settings'
const before = ref<number>()
const days = ref('')
const open = ref(false)
const failed = ref(false)
const busy = ref(false)
const done = ref(false)
const wrong = ref(false)
const error = ref('')
const wanted = computed(() => (/^\d{1,3}$/.test(days.value.trim()) ? Number(days.value) : 0))
const valid = computed(() => wanted.value >= 7 && wanted.value <= 365)
const today = ref(new Date())
/** The day before which every run goes, if fewer days would delete some. The server counts
 * from the minute, so runs of the day that it is in the middle of go until tonight too. */
const from = computed(() => {
  if (!valid.value || wanted.value >= before.value!) return ''
  const day = new Date(today.value)
  day.setDate(day.getDate() - wanted.value + 1)
  return day.toLocaleDateString(locale.value, { dateStyle: 'long' })
})

async function load() {
  failed.value = false
  try {
    before.value = (await api.GET(path)).data?.keepDays
    failed.value = !before.value
    days.value = String(before.value ?? '')
  } catch {
    failed.value = true
  }
}
onMounted(load)

function start() {
  days.value = String(before.value)
  done.value = wrong.value = false
  error.value = ''
  today.value = new Date()
  open.value = true
}

async function save() {
  if (busy.value) return
  error.value = ''
  wrong.value = !valid.value
  if (wrong.value) return focusError('#job-settings')
  const warned = from.value
  today.value = new Date()
  if (from.value !== warned) return // a new day has begun, so the warning says something else now
  const keepDays = wanted.value
  busy.value = true
  try {
    const { response } = await api.PUT(path, { body: { keepDays, before: before.value! } })
    if (response.ok) {
      before.value = keepDays
      open.value = false
      done.value = true
    } else if (response.status === 409) {
      await load()
      error.value = 'jobs.keepStale'
    } else error.value = 'error.save'
  } catch {
    error.value = 'error.save'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <EmptyState v-if="failed" :title="t('error.title')" :text="t('error.text')"><AppButton @click="load">{{ t('error.retry') }}</AppButton></EmptyState>
  <LoadingSpinner v-else-if="!before" />
  <template v-else>
    <p class="mb-4">{{ t('jobs.keep') }}: <strong>{{ before }}</strong></p>
    <AppButton @click="start">{{ t('action.editSettings') }}</AppButton>
    <p role="status" class="mt-4">{{ done ? t('libraries.saved') : '' }}</p>
    <AppDialog v-model:open="open" :title="t('action.editSettings')" :dirty="days !== String(before)" :busy="busy">
      <form id="job-settings" novalidate @submit.prevent="save">
        <FormField :label="t('jobs.keep')" :error="wrong ? t('jobs.keepWrong') : ''"><TextInput v-model="days" inputmode="numeric" :disabled="busy" @update:model-value="wrong = false" /></FormField>
        <p role="status" class="mt-4 font-bold text-accent">{{ from ? t('jobs.keepFrom', { date: from }) : '' }}</p>
        <p role="alert" class="font-bold text-accent">{{ error ? t(error) : '' }}</p>
      </form>
      <template #footer="{ close }">
        <AppButton :disabled="busy" @click="close">{{ t('action.cancel') }}</AppButton>
        <AppButton type="submit" form="job-settings" variant="primary" :busy="busy" :disabled="wanted === before">{{ t('action.save') }}</AppButton>
      </template>
    </AppDialog>
  </template>
</template>
