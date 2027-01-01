<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AppPager from '../ui/AppPager.vue'
import DataTable from '../ui/DataTable.vue'
import HtmlOutput from './HtmlOutput.vue'
import { plain } from './notebook'
import PictureOutput from './PictureOutput.vue'
import type { Output } from './running'

// What a cell showed, now or when its file was saved. All of it is data: nothing in it
// runs, loads something or leaves its place.
const props = defineProps<{ outputs: Output[]; label: string }>()
const { t, locale } = useI18n()
const size = 100
const starts = ref<Record<number, number>>({})
const count = (rows: unknown[], more?: boolean) => t(more ? 'sql.first' : 'sql.rows', { count: new Intl.NumberFormat(locale.value).format(rows.length) })
/** Each has its own name, so that a screen reader tells them apart. */
const name = (i: number) => (props.outputs.length > 1 ? `${props.label} · ${i + 1}` : props.label)
const error = (o: Output) => plain(o.trace || [o.name, o.message].filter(Boolean).join(': '))
</script>

<template>
  <template v-for="(one, i) in outputs" :key="i">
    <pre v-if="one.kind === 'text' || one.kind === 'error'" dir="ltr" tabindex="0" role="region" :aria-label="name(i)" :class="{ 'text-accent': one.kind === 'error' }" class="max-h-96 overflow-auto text-sm">{{ one.kind === 'error' ? error(one) : plain(one.text ?? '') }}</pre>
    <div v-else-if="one.kind === 'table'" class="grid grid-cols-1 gap-2 bg-bg">
      <DataTable :label="name(i)" :columns="(one.columns ?? []).map((c) => c.name)" :rows="(one.rows ?? []).slice(starts[i] ?? 0, (starts[i] ?? 0) + size)" />
      <AppPager v-if="(one.rows?.length ?? 0) > size" :start="starts[i] ?? 0" :total="one.rows!.length" :size="size" @update:start="starts[i] = $event" />
      <p class="px-3 pb-2 text-sm text-muted">{{ count(one.rows ?? [], one.more) }}</p>
    </div>
    <PictureOutput v-else-if="one.kind === 'picture'" :type="one.type ?? ''" :data="one.data ?? ''" :label="name(i)" :broken="t('notebooks.outputHidden', { kind: one.type ?? '' })" />
    <template v-else-if="one.kind === 'packages'">
      <DataTable :label="t('notebooks.packages')" :columns="[t('notebooks.package'), t('notebooks.version'), t('notebooks.licence')]" :rows="(one.packages ?? []).map((p) => [p.name, p.version, p.licence])" class="bg-bg" />
      <p v-if="one.restart" class="font-bold">{{ t('notebooks.needsRestart') }}</p>
    </template>
    <HtmlOutput v-else-if="one.kind === 'html'" :html="one.html ?? ''" :label="name(i)" />
    <p v-else-if="one.kind === 'dropped'" class="text-sm text-muted">{{ one.name ? t('notebooks.outputHidden', { kind: one.name }) : t('notebooks.tooMuch') }}</p>
  </template>
</template>
