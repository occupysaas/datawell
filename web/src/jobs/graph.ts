import type { Schemas } from '../api/client'

export type Step = Pick<Schemas['JobStep'], 'task_key' | 'depends_on' | 'tries' | 'label' | 'run_if'>

export function layout(steps: Step[]) {
  const columns = new Map<string, number>()
  const byKey = new Map(steps.map(s => [s.task_key, s]))
  function column(key: string): number {
    if (!columns.has(key)) {
      const parents = byKey.get(key)?.depends_on ?? []
      columns.set(key, Math.max(-1, ...parents.map(column)) + 1)
    }
    return columns.get(key)!
  }
  const heights: number[] = []
  const nodes = steps.map(step => {
    const x = column(step.task_key)
    const y = heights[x] ?? 0
    heights[x] = y + 1
    return { step, x, y }
  })
  const positions = new Map(nodes.map(n => [n.step.task_key, n]))
  const edges = nodes.flatMap(to => to.step.depends_on.map(key => ({ from: positions.get(key)!, to })))
  return { nodes, edges, width: heights.length, height: Math.max(0, ...heights) }
}

// As in repair.go, follow dependencies even through successful steps.
export function repairSteps(steps: Step[], result: string) {
  // A run can fail before its first step. Repair then starts every step.
  if (steps.every(s => !s.tries.length)) {
    return ['FAILED', 'CANCELED', 'TIMEDOUT'].includes(result) ? steps.map(s => s.task_key) : []
  }
  const below = new Set<string>()
  return layout(steps).nodes.sort((a, b) => a.x - b.x).flatMap(({ step }) => {
    const state = step.tries.at(-1)?.state ?? ''
    const failed = ['FAILED', 'TIMEDOUT', 'CANCELED'].includes(state)
    if (!failed && !step.depends_on.some(key => below.has(key))) return []
    below.add(step.task_key)
    return failed || ['UPSTREAM_FAILED', 'UPSTREAM_CANCELED', 'EXCLUDED'].includes(state) ? [step.task_key] : []
  })
}
