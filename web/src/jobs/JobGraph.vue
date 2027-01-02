<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { languages } from '../i18n'
import AppButton from '../ui/AppButton.vue'
import AppDialog from '../ui/AppDialog.vue'
import { layout, type Step } from './graph'
import { state } from './jobs'
import StepOutput from './StepOutput.vue'

const props = defineProps<{ steps: Step[]; run?: number; ended?: boolean; editable?: boolean; readOnly?: boolean }>()
defineEmits<{ edit: [key: string] }>()
const { t, locale } = useI18n()
const graph = computed(() => layout(props.steps))
const rtl = computed(() => languages.find(l => l.code === locale.value)?.dir === 'rtl')
const left = (x: number) => (rtl.value ? graph.value.width - x - 1 : x) * 240 + 24
// Pass above the boxes when a dependency skips a column.
function line(from: { x: number; y: number }, to: { x: number; y: number }) {
  const start = left(from.x) + (rtl.value ? -16 : 208)
  const end = left(to.x) + (rtl.value ? 208 : -16)
  const across = to.x - from.x > 1 ? `V${from.y * 92 + 4} H${end}` : ''
  return `M${left(from.x) + 96} ${from.y * 92 + 46} H${start} ${across} L${end} ${to.y * 92 + 46} H${left(to.x) + 96}`
}
const selected = ref('')
const current = computed(() => props.steps.find(s => s.task_key === selected.value))
function status(s: Step) {
  if (!props.run) return ''
  if (!s.tries.length && props.ended) return t('notebooks.dropped')
  return state(s.tries.at(-1)?.state ?? 'PENDING', t)
}
</script>

<template>
  <div class="grid min-w-0 grid-cols-1 gap-4 py-4 lg:grid-cols-3">
    <div aria-hidden="true" tabindex="-1" class="max-h-96 self-start overflow-auto rounded border border-hair lg:col-span-2">
      <svg :width="graph.width * 240" :height="graph.height * 92" focusable="false">
        <g v-for="({ from, to }, i) in graph.edges" :key="i" class="stroke-muted" fill="none">
          <path :d="line(from, to)" />
          <path :d="`M${left(to.x)+(rtl ? 192 : 0)} ${to.y*92+46} l${rtl ? 7 : -7} -5 v10 Z`" class="fill-muted" />
        </g>
        <g v-for="{ step, x, y } in graph.nodes" :key="step.task_key" :transform="`translate(${left(x)} ${y*92+10})`">
          <rect width="192" height="72" rx="6" class="fill-bg stroke-rule" />
          <svg width="192" height="72">
            <title>{{ step.task_key }} {{ status(step) }}</title>
            <text x="96" :y="run ? 27 : 41" text-anchor="middle" class="fill-ink text-sm font-bold">{{ step.task_key }}</text>
            <text x="96" y="52" text-anchor="middle" class="text-xs" :class="['FAILED','TIMEDOUT'].includes(step.tries.at(-1)?.state ?? '') ? 'fill-accent' : 'fill-muted'">{{ status(step) }}</text>
          </svg>
        </g>
      </svg>
    </div>
    <ul class="min-w-0 wrap-anywhere">
      <li v-for="s in steps" :key="s.task_key" class="border-t border-hair py-2">
        <p v-if="readOnly"><bdi class="font-bold">{{ s.task_key }}</bdi> · <bdi>{{ s.label }}</bdi></p>
        <AppButton v-else @click="editable ? $emit('edit', s.task_key) : selected = s.task_key"><bdi>{{ s.task_key }}</bdi></AppButton>
        {{ status(s) }}
        <p v-if="s.depends_on.length" class="text-sm text-muted">{{ t('jobs.after') }} <bdi>{{ s.depends_on.join(', ') }}</bdi></p>
      </li>
    </ul>
    <AppDialog v-if="current" :open="true" :wide="!!run" :title="current.task_key" @update:open="selected = ''">
      <p dir="auto">{{ current.label || current.task_key }}</p>
      <p v-if="current.depends_on.length">{{ t('jobs.after') }} <bdi>{{ current.depends_on.join(', ') }}</bdi></p>
      <p v-if="current.run_if">{{ state(current.run_if, t) }}</p>
      <section v-for="(one, i) in current.tries" :key="one.step_id" class="grid grid-cols-1 gap-2 border-t border-hair py-3 wrap-anywhere">
        <h3>{{ t('jobs.try') }} {{ i+1 }} · {{ state(one.state, t) }}</h3>
        <p dir="auto">{{ one.message }}</p>
        <StepOutput v-if="run" :key="one.ended" :id="run" :step="one.step_id" />
      </section>
    </AppDialog>
  </div>
</template>
