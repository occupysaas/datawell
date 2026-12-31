<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, useId, useTemplateRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import EmptyState from '../ui/EmptyState.vue'
import FormField from '../ui/FormField.vue'
import FormRow from '../ui/FormRow.vue'
import SelectInput from '../ui/SelectInput.vue'
import { columnsOf, fitting, mostSeries, parts, pointsOf, range, type Chart, type Point } from './chart'
import type { Rows } from './statement'

// Bars or lines for the rows on the page. The table beside it has the same values, also
// for people who can't see the chart. It is drawn from left to right in every language.
const props = defineProps<{ result: Rows }>()
/** What someone chose. Without it, the chart shows a first idea. */
const model = defineModel<Chart>()
const { t, locale } = useI18n()
const columns = computed(() => columnsOf(props.result))
const chart = computed(() => fitting(props.result, model.value))
const kinds = computed(() => [{ value: 'bar', label: t('chart.bars') }, { value: 'line', label: t('chart.lines') }])
const names = computed(() => columns.value.all.map((name) => ({ value: name, label: name })))
/** The columns that place `at` can have. An empty one takes the place away. */
const free = (at: number) => [
  ...(at || chart.value!.y.length > 1 ? [{ value: '', label: t('state.none') }] : []),
  ...columns.value.numbers.filter((name) => name === chart.value!.y[at] || !chart.value!.y.includes(name)).map((name) => ({ value: name, label: name })),
]
const places = computed(() => Math.min(mostSeries, columns.value.numbers.length, (chart.value?.y.length ?? 0) + 1))
const choose = (change: Partial<Chart>) => (model.value = { ...chart.value!, ...change })
function put(at: number, name: string) {
  const y = [...chart.value!.y]
  if (name) y[at] = name
  else y.splice(at, 1)
  choose({ y })
}
/** A column keeps its color when others come and go, as long as there are colors for all. */
const color = (name: string) => (columns.value.numbers.length > mostSeries ? chart.value!.y : columns.value.numbers).indexOf(name)
const strokes = ['stroke-series-1', 'stroke-series-2', 'stroke-series-3', 'stroke-series-4', 'stroke-series-5']
const fills = ['fill-series-1', 'fill-series-2', 'fill-series-3', 'fill-series-4', 'fill-series-5']

const box = useTemplateRef<HTMLElement>('box')
const room = ref(600)
let size: ResizeObserver | undefined
onMounted(() => {
  size = new ResizeObserver(([entry]) => { if (entry!.contentRect.width) room.value = Math.floor(entry!.contentRect.width) })
})
onBeforeUnmount(() => size?.disconnect())
watch(box, (now, before) => {
  if (before) size?.unobserve(before)
  if (now) size?.observe(now)
}, { flush: 'post' })

const [height, top, bottom] = [320, 12, 32]
const points = computed(() => (chart.value ? pointsOf(props.result, chart.value) : []))
const axis = computed(() => range(points.value, chart.value?.kind ?? 'bar'))
const number = computed(() => {
  const { steps } = axis.value
  const most = Math.max(...steps.map(Math.abs))
  // Very large and very small numbers would take too much room.
  const look: Intl.NumberFormatOptions = most >= 1e15 || (most > 0 && most < 1e-6) ? { notation: 'scientific' } : most >= 10_000 ? { notation: 'compact' } : {}
  // As few digits as tell the steps apart.
  for (const maximumSignificantDigits of [4, 6, 9, 12, 15, 17]) {
    const format = new Intl.NumberFormat(locale.value, { ...look, maximumSignificantDigits })
    if (maximumSignificantDigits === 17 || new Set(steps.map((n) => format.format(n))).size === steps.length) return (n: number) => format.format(n)
  }
  return String
})
const start = computed(() => 16 + 7 * Math.max(...axis.value.steps.map((n) => number.value(n).length)))
/** Bars need room of their own, so many of them scroll. */
const width = computed(() => {
  const least = chart.value?.kind === 'bar' ? points.value.length * (chart.value.y.length * 5 + 4) + start.value + 16 : 0
  return Math.max(room.value, 200, least)
})
const x = (at: number) => start.value + at * (width.value - start.value - 16)
const y = (value: number) => {
  // Halves, because the whole distance can be more than the largest number.
  const { low, high } = axis.value
  return top + (1 - (value / 2 - low / 2) / (high / 2 - low / 2)) * (height - top - bottom)
}
const band = computed(() => (width.value - start.value - 16) / Math.max(1, points.value.length))
const short = (text: string) => ([...text].length > 12 ? `${[...text].slice(0, 11).join('')}…` : text)
/** So many names below the axis that none covers another. */
const labels = computed(() => {
  let end = -Infinity
  return points.value.flatMap(({ label, at }, i) => {
    const middle = Math.min(Math.max(x(at), 44), width.value - 44)
    if (middle - end < 92) return []
    end = middle
    return [{ i, x: middle, text: short(label) }]
  })
})
const bars = computed(() => {
  if (chart.value?.kind !== 'bar') return []
  const count = chart.value.y.length
  const thick = Math.min(24, Math.max(3, (band.value * 0.8 - 2 * (count - 1)) / count))
  const zero = y(0)
  return points.value.flatMap((point, i) => point.values.flatMap((value, s) => {
    if (value === null) return []
    const left = x(point.at) - (count * thick + 2 * (count - 1)) / 2 + s * (thick + 2)
    const end = y(value)
    const r = Math.min(4, thick / 2, Math.abs(end - zero))
    const toward = end < zero ? 1 : -1 // from the end back to zero
    // Round where the value is, square at zero.
    return [{ key: `${i}-${s}`, i, s, d: `M${left} ${zero}V${end + toward * r}Q${left} ${end} ${left + r} ${end}H${left + thick - r}Q${left + thick} ${end} ${left + thick} ${end + toward * r}V${zero}Z` }]
  }))
})
const lines = computed(() => chart.value?.kind !== 'line' ? [] : chart.value.y.flatMap((_, s) => parts(points.value, s).map((part) => ({
  key: `${s}-${part[0]}`, s, d: part.map((i, n) => `${n ? 'L' : 'M'}${x(points.value[i]!.at)} ${y(points.value[i]!.values[s]!)}`).join(''),
}))))
const dots = computed(() => {
  if (chart.value?.kind !== 'line') return []
  const all = points.value.length <= 30
  return chart.value.y.flatMap((_, s) => parts(points.value, s).flatMap((part) => (all || part.length === 1 || part.includes(active.value) ? part : [])
    .filter((i) => all || part.length === 1 || i === active.value).map((i) => ({ key: `${s}-${i}`, s, x: x(points.value[i]!.at), y: y(points.value[i]!.values[s]!) }))))
})

// The values at one place, by pointing at it or with the arrow keys.
const active = ref(-1)
watch(chart, () => (active.value = -1))
const now = computed(() => points.value[active.value])
function point(event: PointerEvent) {
  const area = (event.currentTarget as Element).getBoundingClientRect()
  const [left, down] = [event.clientX - area.left, event.clientY - area.top]
  // The nearest place along the axis. If several points share it, the one that is nearest there.
  const away = (p: Point) => [Math.abs(x(p.at) - left), Math.min(...p.values.map((v) => (v === null ? Infinity : Math.abs(y(v) - down))))] as const
  let best = -1
  let least: readonly [number, number] = [Infinity, Infinity]
  points.value.forEach((p, i) => {
    const now = away(p)
    if (best < 0 || now[0] < least[0] || (now[0] === least[0] && now[1] < least[1])) [best, least] = [i, now]
  })
  active.value = best
}
function move(event: KeyboardEvent) {
  const last = points.value.length - 1
  const to = { ArrowRight: Math.min(last, active.value + 1), ArrowLeft: Math.max(0, active.value - 1), Home: 0, End: last }[event.key]
  if (to === undefined) return
  event.preventDefault()
  active.value = to
  const area = box.value!
  area.scrollLeft = x(points.value[to]!.at) - area.clientWidth / 2
}
const about = useId()
</script>

<template>
  <EmptyState v-if="!chart" quiet :title="t(result.rows.length ? 'chart.noNumbers' : 'chart.noRows')" :text="result.rows.length ? t('chart.noNumbersText') : undefined" />
  <template v-else>
    <FormRow>
      <FormField :label="t('chart.kind')"><SelectInput :model-value="chart.kind" :options="kinds" @update:model-value="choose({ kind: $event as Chart['kind'] })" /></FormField>
      <FormField :label="t('chart.along')"><SelectInput :model-value="chart.x" :options="names" @update:model-value="choose({ x: $event })" /></FormField>
      <FormField v-for="i in places" :key="i" :label="t('chart.values', { number: i })"><SelectInput :model-value="chart.y[i - 1] ?? ''" :options="free(i - 1)" @update:model-value="put(i - 1, $event)" /></FormField>
    </FormRow>
    <p v-if="result.truncated" class="mb-2 text-sm text-muted">{{ t('chart.first') }}</p>
    <div :id="about" class="mb-2 min-h-12" role="status">
      <ul class="flex flex-wrap gap-x-5 gap-y-1">
        <li v-for="(name, s) in chart.y" :key="name" class="flex items-center gap-2 wrap-anywhere">
          <svg viewBox="0 0 14 14" class="size-3.5 shrink-0" aria-hidden="true"><rect width="14" :height="chart.kind === 'bar' ? 14 : 4" :y="chart.kind === 'bar' ? 0 : 5" rx="2" :class="fills[color(name)]" /></svg>
          <span><bdi>{{ name }}</bdi><template v-if="now">{{ ' ' }}<bdi class="font-bold">{{ now.texts[s] ?? 'NULL' }}</bdi></template></span>
        </li>
      </ul>
      <p class="text-sm text-muted"><template v-if="now"><bdi>{{ chart.x }}</bdi> <bdi class="font-bold text-ink">{{ now.label }}</bdi></template><template v-else>{{ t('chart.point') }}</template></p>
    </div>
    <div ref="box" dir="ltr" role="group" tabindex="0" :aria-label="t('chart.title')" :aria-describedby="about" class="max-w-full overflow-x-auto rounded border border-hair" @keydown="move">
      <svg :width="width" :height="height" :viewBox="`0 0 ${width} ${height}`" class="block text-xs" aria-hidden="true" @pointermove="point" @pointerdown="point" @pointerleave="active = -1">
        <g v-for="step in axis.steps" :key="step">
          <line :x1="start" :x2="width - 16" :y1="y(step)" :y2="y(step)" :class="step === 0 ? 'stroke-muted' : 'stroke-hair'" />
          <text :x="start - 8" :y="y(step) + 4" text-anchor="end" class="fill-muted">{{ number(step) }}</text>
        </g>
        <text v-for="label in labels" :key="label.i" :x="label.x" :y="height - 10" text-anchor="middle" class="fill-muted">{{ label.text }}</text>
        <rect v-if="now && chart.kind === 'bar'" :x="x(now.at) - band / 2" :y="top" :width="band" :height="height - top - bottom" class="fill-tag" />
        <line v-else-if="now" :x1="x(now.at)" :x2="x(now.at)" :y1="top" :y2="height - bottom" class="stroke-muted" />
        <path v-for="bar in bars" :key="bar.key" :d="bar.d" :class="fills[color(chart.y[bar.s]!)]" data-mark />
        <path v-for="line in lines" :key="line.key" :d="line.d" fill="none" stroke-width="2" stroke-linejoin="round" stroke-linecap="round" :class="strokes[color(chart.y[line.s]!)]" data-mark />
        <circle v-for="dot in dots" :key="dot.key" :cx="dot.x" :cy="dot.y" r="4" stroke-width="2" class="stroke-bg" :class="fills[color(chart.y[dot.s]!)]" />
      </svg>
    </div>
  </template>
</template>
