<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { Schemas } from '../api/client'
import { useDates } from '../app/dates'
import AppButton from '../ui/AppButton.vue'

defineProps<{ job: Schemas['JobDetails']; preview?: boolean; busy?: boolean }>()
defineEmits<{ confirm: [source: Schemas['JobSource']] }>()
const { t } = useI18n()
const { formatTime } = useDates()
</script>

<template>
  <div v-for="s in job.sources.filter(s => preview || s.problem)" :key="s.task_key" class="mb-3 wrap-anywhere">
    <bdi>{{ s.task_key }}</bdi> ·
    <RouterLink v-if="s.kind" target="_blank" class="font-bold underline"
      :to="s.kind === 'queries' ? '/sql/' + s.object_id : { path: s.kind === 'files' ? '/notebooks/file' : '/notebooks/open', query: { path: s.label } }">{{ s.label }}</RouterLink>
    <bdi v-else>{{ s.label }}</bdi>
    <span v-if="s.problem"> · {{ t(s.problem === 'missing' ? 'jobs.missing' : 'edit.' + s.problem) }}</span>
    <span v-if="s.by"> · <bdi>{{ s.by }}</bdi></span>
    <span v-if="s.at"> · {{ formatTime(s.at) }}</span>
    <template v-if="s.object_id">
      · #{{ s.version }}
      <AppButton v-if="!preview && job.decides" :disabled="busy" @click="$emit('confirm', s)">{{ t('edit.confirm') }} {{ s.version }}</AppButton>
    </template>
  </div>
</template>
