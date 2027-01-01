<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AppPager from '../ui/AppPager.vue'
import DataTable from '../ui/DataTable.vue'
import { plain } from './notebook'
import PictureOutput from './PictureOutput.vue'
import type { Result } from './running'

// What a cell showed when this person ran it. All of it is data: nothing in it runs.
const props = defineProps<{ result: Result; number: number; changed: boolean }>()
const { t, locale } = useI18n()
const size = 100
const starts = ref<Record<number, number>>({})
const states = { QUEUED: 'notebooks.waits', RUNNING: 'sql.running', SUCCEEDED: 'sql.done', FAILED: 'notebooks.failed', INTERRUPTED: 'sql.stopped', DROPPED: 'notebooks.dropped' } as const
const state = computed(() => t(states[props.result.run.state]))
const label = computed(() => t('notebooks.output', { number: props.number }))
const count = (rows: unknown[], more?: boolean) => t(more ? 'sql.first' : 'sql.rows', { count: new Intl.NumberFormat(locale.value).format(rows.length) })
const error = (o: { name?: string; message?: string; trace?: string }) => plain(o.trace || [o.name, o.message].filter(Boolean).join(': '))
</script>

<template>
  <div role="group" :aria-label="label" class="grid grid-cols-1 gap-2 border-t border-hair bg-tag p-3">
    <p role="status" class="text-sm text-muted">{{ state }}<template v-if="changed"> · {{ t('notebooks.changedSince') }}</template></p>
    <p v-if="result.run.cleared" class="text-sm text-muted">{{ t('notebooks.cleared') }}</p>
    <template v-for="(one, i) in result.outputs" :key="i">
      <pre v-if="one.kind === 'text' || one.kind === 'error'" dir="ltr" tabindex="0" role="region" :aria-label="label" :class="{ 'text-accent': one.kind === 'error' }" class="max-h-96 overflow-auto text-sm">{{ one.kind === 'error' ? error(one) : plain(one.text ?? '') }}</pre>
      <div v-else-if="one.kind === 'table'" class="grid grid-cols-1 gap-2 bg-bg">
        <DataTable :label="label" :columns="(one.columns ?? []).map((c) => c.name)" :rows="(one.rows ?? []).slice(starts[i] ?? 0, (starts[i] ?? 0) + size)" />
        <AppPager v-if="(one.rows?.length ?? 0) > size" :start="starts[i] ?? 0" :total="one.rows!.length" :size="size" @update:start="starts[i] = $event" />
        <p class="px-3 pb-2 text-sm text-muted">{{ count(one.rows ?? [], one.more) }}</p>
      </div>
      <PictureOutput v-else-if="one.kind === 'picture'" :type="one.type ?? ''" :data="one.data ?? ''" :label="label" :broken="t('notebooks.outputHidden', { kind: one.type ?? '' })" />
      <template v-else-if="one.kind === 'packages'">
        <DataTable :label="t('notebooks.packages')" :columns="[t('notebooks.package'), t('notebooks.version'), t('notebooks.licence')]" :rows="(one.packages ?? []).map((p) => [p.name, p.version, p.licence])" class="bg-bg" />
        <p v-if="one.restart" class="font-bold">{{ t('notebooks.needsRestart') }}</p>
      </template>
      <template v-else-if="one.kind === 'html'">
        <pre v-if="one.text" dir="ltr" tabindex="0" role="region" :aria-label="label" class="overflow-auto text-sm">{{ plain(one.text) }}</pre>
        <p v-else class="text-sm text-muted">{{ t('notebooks.outputHidden', { kind: 'HTML' }) }}</p>
      </template>
      <p v-else class="text-sm text-muted">{{ t('notebooks.tooMuch') }}</p>
    </template>
  </div>
</template>
