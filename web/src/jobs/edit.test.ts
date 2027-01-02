import { expect, test } from 'vitest'
import { changes, choice, circular, replace, timing, type Settings, inWords } from './edit'

for (const [kind, expression] of [['daily','0 5 8 * * ?'], ['weekly','0 5 8 ? * MON,FRI'], ['monthly','0 5 8 23 * ?']] as const) {
  test(kind, () => {
    const schedule = { timezone_id: 'Asia/Tokyo', quartz_cron_expression: expression }
    const c = { ...choice({}), kind, zone: schedule.timezone_id, days: ['MON','FRI'], day: '23', time: '08:05' }
    expect(timing(c, {})).toEqual({ schedule })
    expect(choice({ schedule }).kind).toBe(kind)
    expect(timing(choice({ schedule }), {})).toEqual({ schedule })
  })
}

test('manual, hourly and existing periodic schedules', () => {
  expect(timing(choice({}), {})).toEqual({})
  for (const unit of ['HOURS','WEEKS'] as const) {
    const old: Settings = { trigger: { periodic: { interval: 3, unit }, pause_status: 'PAUSED' } }
    expect(choice(old).kind).toBe(unit === 'HOURS' ? 'hours' : 'periodic')
    expect(timing(choice(old), old)).toEqual(old)
  }
})

test('custom schedules stay exactly as written', () => {
  for (const quartz_cron_expression of ['0 00 09 * * ?', '0 5 8 ? * FRI,MON', '0 0 0 L * ?', '1 2 3 * * ?', '0 0 0 ? * MON-FRI']) {
    const old = { schedule: { quartz_cron_expression, timezone_id: 'UTC' } }
    expect(choice(old).kind).toBe('expression')
    expect(timing(choice(old), old)).toEqual(old)
  }
})

const first = { task_key: 'one', unknown: 3, notebook_task: { notebook_path: '/a', extra: true } }
const second = { task_key: 'two', depends_on: [{ task_key: 'one', extra: 5 }] }
const tasks = [first, second, { task_key: 'three', depends_on: [{ task_key: 'two' }] }]
test('send only edits, with complete changed objects', () => {
  const old = { name: 'a', tasks, unknown: true, email_notifications: { on_success: ['a'], extra: 1 } }
  expect(changes(old, { ...old, name: 'b' })).toEqual({ set: { name: 'b' }, remove: [] })
  const email_notifications = { ...old.email_notifications, on_failure: ['b'] }
  expect(changes(old, { ...old, email_notifications }).set).toEqual({ email_notifications })
  const renamed = { ...first, task_key: 'new' }
  const next = replace(tasks, 'one', renamed)
  expect(changes(old, { ...old, tasks: next })).toEqual({ set: { tasks: [renamed, { task_key: 'two', depends_on: [{ task_key: 'new', extra: 5 }] }] }, remove: ['tasks/one'] })
  expect(replace(tasks,'one')[0]?.depends_on).toEqual([])
})
test('direct and indirect circles', () => {
  expect(circular(tasks)).toBe(false)
  for (const task_key of ['one','three']) expect(circular(replace(tasks,'one',{ ...first, depends_on: [{ task_key }] }))).toBe(true)
})

test('a schedule in words', () => {
  const t = (key: string) => key
  const words = (quartz_cron_expression: string) => inWords({ schedule: { quartz_cron_expression, timezone_id: 'UTC' } }, t, 'en')
  expect(words('0 0 2 ? * MON,WED')).toBe('edit.weekly · Mon, Wed · 02:00 · UTC')
  expect(words('0 30 9 31 * ?')).toBe('edit.monthly · edit.day 31 · 09:30 · UTC')
  expect(words('0 0/5 * * * ?')).toBe('edit.expression · 0 0/5 * * * ? · UTC')
  expect(inWords({ trigger: { periodic: { interval: 6, unit: 'HOURS' } } }, t, 'en')).toBe('edit.hours · 6')
  expect(inWords({}, t, 'en')).toBe('edit.manual')
})
