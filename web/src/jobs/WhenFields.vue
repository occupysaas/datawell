<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api/client'
import FormField from '../ui/FormField.vue'
import FormRow from '../ui/FormRow.vue'
import CheckBox from '../ui/CheckBox.vue'
import SelectInput from '../ui/SelectInput.vue'
import TextInput from '../ui/TextInput.vue'
import LoadingSpinner from '../ui/LoadingSpinner.vue'
import { days, timing, type choice, type Settings } from './edit'
import { nextTime } from './jobs'

const props = defineProps<{ when: ReturnType<typeof choice>; old: Settings }>()
const { t, locale } = useI18n()
const kinds = ['edit.manual','edit.hours','edit.daily','edit.weekly','edit.monthly','edit.expression']
const options = computed(() => kinds.map(key => ({ value: key.slice(5), label: t(key) })).concat(
  props.old.trigger?.periodic && props.old.trigger.periodic.unit !== 'HOURS' ? [{ value: 'periodic', label: props.old.trigger.periodic.interval + ' ' + props.old.trigger.periodic.unit }] : []))
const upcoming = ref<string[]>([])
const error = ref('')
const loading = ref(false)
watch(() => timing(props.when, props.old), (body, _, cleanup) => {
  upcoming.value = []
  error.value = ''
  loading.value = !!(body.schedule || body.trigger)
  if (!loading.value) return
  const controller = new AbortController()
  const signal = controller.signal
  const timer = setTimeout(async () => {
    try {
      const result = await api.POST('/datawell/1/jobs/times', { body, signal })
      if (signal.aborted) return
      if (!result.data) error.value = result.error?.errorMessages?.join(' ') || t('error.title')
      else {
        error.value = result.data.problem || ''
        upcoming.value = result.data.next.map(n => nextTime(n, props.when.zone, locale.value))
      }
    } catch {
      if (!signal.aborted) error.value = t('error.title')
    } finally {
      if (!signal.aborted) loading.value = false
    }
  }, 300)
  cleanup(() => { clearTimeout(timer); controller.abort() })
}, { immediate: true })
</script>

<template>
  <FormRow>
    <FormField :label="t('edit.when')"><SelectInput v-model="when.kind" :options="options" /></FormField>
    <FormField v-if="when.kind === 'hours'" :label="t('edit.hours')"><TextInput v-model="when.hours" inputmode="numeric" pattern="[1-9][0-9]*" required /></FormField>
    <FormField v-if="when.kind === 'monthly'" :label="t('edit.day')"><TextInput v-model="when.day" inputmode="numeric" pattern="[1-9]|[12][0-9]|3[01]" required /></FormField>
    <FormField v-if="when.kind === 'expression'" :label="t('edit.expression')"><TextInput v-model="when.expression" dir="ltr" /></FormField>
    <FormField v-if="['daily','weekly','monthly'].includes(when.kind)" :label="t('edit.time')"><TextInput v-model="when.time" dir="ltr" pattern="([01][0-9]|2[0-3]):[0-5][0-9]" required /></FormField>
    <FormField v-if="!['manual','hours','periodic'].includes(when.kind)" :label="t('edit.zone')"><TextInput v-model="when.zone" dir="ltr" /></FormField>
  </FormRow>
  <div v-if="when.kind === 'weekly'" class="flex flex-wrap gap-2">
    <CheckBox v-for="(d,i) in days" :key="d" :label="new Date(2024,0,i+1).toLocaleDateString(locale,{ weekday:'short' })"
      :model-value="when.days.includes(d)" @update:model-value="on => when.days = on ? [...when.days,d] : when.days.filter(x => x !== d)" />
  </div>
  <LoadingSpinner v-if="loading" />
  <p v-else-if="error" role="alert">{{ error }}</p>
  <p v-else-if="upcoming.length" role="status">{{ t('jobs.next') }} · {{ upcoming.join(' · ') }}</p>
</template>
