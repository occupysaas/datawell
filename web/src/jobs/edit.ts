import type { CompatibleSchemas } from '../api/client'

export type Settings = CompatibleSchemas['JobsJobSettings']
export type Task = CompatibleSchemas['JobsTask']
export const events = ['on_start', 'on_success', 'on_duration_warning_threshold_exceeded'] as const
export const kinds = ['edit.manual', 'edit.hours', 'edit.daily', 'edit.weekly', 'edit.monthly', 'edit.expression']
export const days = 'MON TUE WED THU FRI SAT SUN'.split(' ')

export function choice({ schedule, trigger }: Settings): { kind: string; zone: string; hours: string; expression: string; time: string; day: string; days: string[] } {
  const expression = schedule?.quartz_cron_expression ?? ''
  const periodic = trigger?.periodic
  const c = {
    kind: schedule ? 'expression' : periodic ? periodic.unit === 'HOURS' ? 'hours' : 'periodic' : 'manual',
    zone: schedule?.timezone_id ?? Intl.DateTimeFormat().resolvedOptions().timeZone,
    hours: String(periodic?.interval ?? 1), expression, time: '09:00', day: '1', days: ['MON'],
  }
  const [, minute, hour, date, , week] = expression.split(' ')
  if (!schedule || !minute || !hour || !date || !week) return c
  if (!['*','?'].includes(date) && !/^([1-9]|[12][0-9]|3[01])$/.test(date)) return c
  const simple = { ...c, time: hour.padStart(2,'0') + ':' + minute.padStart(2,'0'),
    kind: date === '?' ? 'weekly' : date === '*' ? 'daily' : 'monthly',
    days: week === '?' ? c.days : days.filter(d => week.split(',').includes(d)),
    day: Number(date) ? date : '1' }
  return timing(simple, {}).schedule?.quartz_cron_expression === expression ? simple : c
}

/** 2024 began on a Monday. */
export const weekday = (day: string, locale: string) => new Date(2024, 0, days.indexOf(day) + 1).toLocaleDateString(locale, { weekday: 'short' })

/** When a job starts, in words. An expression that no simple choice has stays as it is. */
export function inWords(s: Settings, t: (key: string) => string, locale: string) {
  const c = choice(s)
  if (c.kind === 'periodic') return s.trigger!.periodic!.interval + ' ' + s.trigger!.periodic!.unit
  const more = { manual: [], hours: [c.hours], daily: [c.time], weekly: [c.days.map(d => weekday(d, locale)).join(', '), c.time],
    monthly: [t('edit.day') + ' ' + c.day, c.time], expression: [c.expression] }[c.kind] ?? []
  return [t(kinds.find(k => k.slice(5) === c.kind)!), ...more, ...(s.schedule ? [c.zone] : [])].join(' · ')
}

export function timing(c: ReturnType<typeof choice>, old: Settings): Pick<Settings,'schedule'|'trigger'> {
  const pause = (old.schedule ?? old.trigger)?.pause_status
  const status = pause ? { pause_status: pause } : {}
  if (c.kind === 'manual') return {}
  if (c.kind === 'periodic') return { trigger: old.trigger! }
  if (c.kind === 'hours') return { trigger: { ...old.trigger, ...status, periodic: { ...old.trigger?.periodic, interval: Number(c.hours), unit: 'HOURS' } } }
  const [hour, minute] = c.time.split(':')
  const date = c.kind === 'weekly' ? '? * ' + days.filter(d => c.days.includes(d)).join(',') : (c.kind === 'monthly' ? c.day : '*') + ' * ?'
  const expression = c.kind === 'expression' ? c.expression : `0 ${Number(minute)} ${Number(hour)} ${date}`
  return { schedule: { ...old.schedule, ...status, timezone_id: c.zone, quartz_cron_expression: expression } }
}

export function replace(tasks: Task[], key: string, step?: Task) {
  const next = key ? tasks.filter(t => t.task_key !== key || step).map(t => t.task_key === key ? step! : t) : [...tasks, step!]
  return next.map(t => {
    if (!t.depends_on?.some(d => d.task_key === key)) return t
    const depends_on = t.depends_on.flatMap(d => d.task_key !== key ? [d] : step ? [{ ...d, task_key: step.task_key }] : [])
    return { ...t, depends_on }
  })
}

export function circular(tasks: Task[]) {
  const remaining = new Map(tasks.map(t => [t.task_key, t.depends_on ?? []]))
  while (remaining.size) {
    const ready = [...remaining].find(([, deps]) => deps.every(d => !remaining.has(d.task_key)))
    if (!ready) return true
    remaining.delete(ready[0])
  }
  return false
}

export function changes(before: Settings, after: Settings) {
  const remove = Object.keys(before).filter(k => !(k in after))
  const old = new Map(before.tasks?.map(t => [t.task_key, t]))
  const set: Record<string, unknown> = {}
  for (const [key, value] of Object.entries(after)) {
    if (key === 'tasks') {
      const changed = after.tasks!.filter(t => JSON.stringify(t) !== JSON.stringify(old.get(t.task_key)))
      if (changed.length) set.tasks = changed
      for (const k of old.keys()) if (!after.tasks!.some(t => t.task_key === k)) remove.push('tasks/' + k)
    } else if (JSON.stringify(value) !== JSON.stringify(before[key as keyof Settings])) set[key] = value
  }
  return { set, remove }
}
