import type { Rows } from './statement'

// What a chart needs to know, without drawing anything.
export interface Chart { kind: 'bar' | 'line'; x: string; y: string[] }
export const mostSeries = 5

export const numeric = /^[+-]?(\d+(\.\d*)?|\.\d+)(e[+-]?\d+)?$/i
/** Spark writes these for numbers that a chart can't show. */
const special = new Set(['NaN', 'Infinity', '-Infinity'])
/** The number in a cell, or null if there is none to draw. */
export function toNumber(value: string | null | undefined) {
  if (value == null || !numeric.test(value)) return null
  const n = Number(value)
  return Number.isFinite(n) ? n : null
}
/** The names of the columns. One that repeats gets a number, so that each can be chosen. */
export function namesOf(columns: readonly string[]) {
  const seen = new Set<string>()
  return columns.map((name) => {
    let own = name
    for (let i = 2; seen.has(own); i++) own = `${name} (${i})`
    seen.add(own)
    return own
  })
}
/** All names, and those of the columns that have only numbers. */
export function columnsOf({ columns, rows }: Rows) {
  const all = namesOf(columns)
  const numbers = all.filter((name) => {
    const at = all.indexOf(name)
    return rows.some((row) => toNumber(row[at]) !== null) && rows.every((row) => row[at] == null || special.has(row[at]) || numeric.test(row[at]))
  })
  return { all, numbers }
}

const day = /^\d{4}-\d{2}-\d{2}([ T]\d{2}:\d{2}(:\d{2}(\.\d+)?)?)?$/
/** A date or time as a number, or null. */
export function toTime(value: string | null | undefined) {
  if (value == null || !day.test(value)) return null
  const text = value.replace(' ', 'T').replace(/(\.\d{3})\d+$/, '$1')
  const time = Date.parse(text.includes('T') ? `${text}Z` : text)
  return Number.isNaN(time) ? null : time
}

/** What is chosen, as far as the result still has it, or else a first idea. */
export function fitting(result: Rows, wanted?: Chart): Chart | undefined {
  const { all, numbers } = columnsOf(result)
  if (!numbers.length) return undefined
  if (wanted) {
    const y = wanted.y.filter((name) => numbers.includes(name)).slice(0, mostSeries)
    if (y.length && all.includes(wanted.x)) return { ...wanted, y }
  }
  const x = all.find((name) => !numbers.includes(name)) ?? all[0]!
  const at = all.indexOf(x)
  const y = numbers.find((name) => name !== x) ?? numbers[0]!
  return { kind: result.rows.length > 1 && result.rows.every((row) => toTime(row[at]) !== null) ? 'line' : 'bar', x, y: [y] }
}

/** Round steps that cover both ends, about `count` of them. */
export function ticks(low: number, high: number, count = 5) {
  // Halves first, because the difference of two very large numbers can be infinite.
  const rough = (high / count - low / count) || Math.abs(high) / count || 1
  const power = 10 ** Math.floor(Math.log10(rough))
  const step = ([1, 2, 5].find((n) => n * power >= rough) ?? 10) * power
  if (!Number.isFinite(step) || step === 0) return [low, high]
  const out: number[] = []
  for (let i = Math.floor(low / step); i <= Math.ceil(high / step) && out.length < 20; i++) out.push(Number((i * step).toPrecision(15)))
  // Numbers that are too close for steps between them only get their ends.
  return out.length > 1 && out.every((n, i) => Number.isFinite(n) && (!i || n > out[i - 1]!)) ? out : [low, high]
}

export interface Point { label: string; at: number; values: (number | null)[]; texts: (string | null)[] }
/** The points from left to right. `at` is between 0 and 1. */
export function pointsOf({ columns, rows }: Rows, chart: Chart) {
  const names = namesOf(columns)
  const x = names.indexOf(chart.x)
  const y = chart.y.map((name) => names.indexOf(name))
  const found = rows.map((row) => ({ label: row[x] ?? 'NULL', row, values: y.map((i) => toNumber(row[i])), texts: y.map((i) => row[i] ?? null) }))
  // A line keeps the distances between numbers and dates. Everything else is side by side.
  for (const read of chart.kind === 'line' ? [toNumber, toTime] : []) {
    const places = rows.map((row) => read(row[x]))
    if (rows.length < 2 || places.some((p) => p === null)) continue
    const [low, high] = [places.reduce((a, b) => Math.min(a!, b!)), places.reduce((a, b) => Math.max(a!, b!))] as [number, number]
    if (low === high) continue
    return found.map(({ label, values, texts }, i): Point => ({ label, values, texts, at: (places[i]! / 2 - low / 2) / (high / 2 - low / 2) })).sort((a, b) => a.at - b.at)
  }
  return found.map(({ label, values, texts }, i): Point => ({ label, values, texts, at: (i + 0.5) / rows.length }))
}
/** The ends of the axis. Bars always start at zero. */
export function range(points: Point[], kind: Chart['kind']) {
  const all = points.flatMap((p) => p.values).filter((v) => v !== null)
  let [low, high] = [all.reduce((a, b) => Math.min(a, b), Infinity), all.reduce((a, b) => Math.max(a, b), -Infinity)]
  if (!all.length) [low, high] = [0, 1]
  if (kind === 'bar') [low, high] = [Math.min(0, low), Math.max(0, high)]
  if (low === high) [low, high] = low ? [Math.min(0, low), Math.max(0, high)] : [0, 1]
  const steps = ticks(low, high)
  return { low: steps[0]!, high: steps.at(-1)!, steps }
}
/** The parts of a line. A missing value leaves a gap. */
export function parts(points: Point[], series: number) {
  const out: number[][] = []
  let open: number[] | undefined
  points.forEach((point, i) => {
    if (point.values[series] === null) open = undefined
    else if (open) open.push(i)
    else out.push((open = [i]))
  })
  return out
}
