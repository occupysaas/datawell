import { expect, test } from 'vitest'
import { layout, repairSteps } from './graph'
import { duration, nextTime, state } from './jobs'
import en from '../locales/en.json'

const step = (task_key: string, ...depends_on: string[]) => ({ task_key, depends_on, tries: [] })
test('one step and a chain in reverse order', () => {
  expect(layout([step('a')])).toMatchObject({ width: 1, height: 1, edges: [] })
  const chain = Array.from({ length: 100 }, (_, i) => i ? step(String(i), String(i - 1)) : step('0'))
  expect(layout(chain.reverse())).toMatchObject({ width: 100, height: 1 })
})
test('crossing lines and several ends use the longest path', () => {
  const graph = layout([step('a'), step('b'), step('c','b'), step('d','a'), step('e','a','c')])
  expect(graph.nodes.map(n => [n.x,n.y])).toEqual([[0,0],[0,1],[1,0],[1,1],[2,0]])
  expect(graph.edges).toHaveLength(4)
})
test('repair follows skipped descendants through a successful step', () => {
  const steps = ['FAILED','SUCCESS','EXCLUDED'].map((state,i) => ({
    ...step(String(i), ...(i ? [String(i-1)] : [])), tries: [{ state, attempt: 0, step_id: i, repair: 0, message: '' }],
  }))
  expect(repairSteps(steps.reverse(), 'FAILED')).toEqual(['0','2'])
})
test('states and local times', () => {
  const t = (key: string) => en[key as keyof typeof en] ?? key
  expect(state('UPSTREAM_FAILED', t)).toBe('An earlier step failed')
  for (const code of ['QUEUED', 'PENDING', 'WAITING', 'STARTING', 'RUNNING', 'WAITING_FOR_RETRY',
    'FAILED', 'SUCCESS', 'SUCCESS_WITH_FAILURES', 'TIMEDOUT', 'CANCELED', 'UPSTREAM_CANCELED',
    'EXCLUDED', 'MAXIMUM_CONCURRENT_RUNS_REACHED', 'SKIPPED', 'TERMINATED']) {
    expect(state(code, t)).not.toBe(code)
  }
  expect(state('NEW', t)).toBe('NEW')
  const start = '2026-06-01T10:00Z'
  expect(nextTime(start, 'Europe/Berlin', 'en-GB')).toContain('12:00')
  expect(duration(start, '2026-06-01T10:04Z', 'en')).toBe('4 min')
})
test('failure before the first try can be repaired but a skipped run cannot', () => {
  const steps = [step('load'), step('send', 'load')]
  expect(repairSteps(steps, 'FAILED')).toEqual(['load', 'send'])
  expect(repairSteps(steps, 'MAXIMUM_CONCURRENT_RUNS_REACHED')).toEqual([])
})
