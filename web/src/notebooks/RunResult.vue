<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import OutputList from './OutputList.vue'
import type { Result } from './running'

// What a cell showed when this person ran it.
const props = defineProps<{ result: Result; number: number; changed: boolean }>()
const { t } = useI18n()
const states = { QUEUED: 'notebooks.waits', RUNNING: 'sql.running', SUCCEEDED: 'sql.done', FAILED: 'notebooks.failed', INTERRUPTED: 'sql.stopped', DROPPED: 'notebooks.dropped' } as const
const state = computed(() => t(states[props.result.run.state]))
const label = computed(() => t('notebooks.output', { number: props.number }))
</script>

<template>
  <div role="group" :aria-label="label" class="grid grid-cols-1 gap-2 border-t border-hair bg-tag p-3">
    <p role="status" class="text-sm text-muted">{{ state }}<template v-if="changed"> · {{ t('notebooks.changedSince') }}</template></p>
    <p v-if="result.run.cleared" class="text-sm text-muted">{{ t('notebooks.cleared') }}</p>
    <OutputList :outputs="result.outputs" :label="label" />
  </div>
</template>
