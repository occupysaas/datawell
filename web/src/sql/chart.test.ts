import { expect, test } from 'vitest'
import { columnsOf, fitting, parts, pointsOf, range, ticks, toNumber, toTime } from './chart'

const result = (columns: string[], ...rows: (string | null)[][]) => ({ columns, rows, truncated: false })
const shops = result(['shop', 'bikes', 'note', 'share'], ['Kyoto', '3', '1', '-0.5'], ['Lyon', null, 'x', 'NaN'])

test('only columns with nothing but numbers can be drawn', () => {
  expect(columnsOf(shops)).toEqual({ all: ['shop', 'bikes', 'note', 'share'], numbers: ['bikes', 'share'] })
  expect(columnsOf(result(['a', 'a'], ['1', 'x']))).toEqual({ all: ['a', 'a (2)'], numbers: ['a'] })
  expect(columnsOf(result(['a', 'a', 'a (2)'], ['1', '2', '3'])).all).toEqual(['a', 'a (2)', 'a (2) (2)'])
  expect(columnsOf(result(['a'], [null]))).toEqual({ all: ['a'], numbers: [] })
  expect(columnsOf(result(['a']))).toEqual({ all: ['a'], numbers: [] })
  expect([toNumber(''), toNumber('0x10'), toNumber('1e999'), toNumber(' 1'), toNumber('-1.5E3')]).toEqual([null, null, null, null, -1500])
})
test('a chart starts with something that makes sense, and keeps what was chosen', () => {
  expect(fitting(shops)).toEqual({ kind: 'bar', x: 'shop', y: ['bikes'] })
  expect(fitting(result(['n', 'day'], ['1', '2026-01-01'], ['2', '2026-01-02']))).toEqual({ kind: 'line', x: 'day', y: ['n'] })
  expect(fitting(result(['n'], ['1']))).toEqual({ kind: 'bar', x: 'n', y: ['n'] })
  expect(fitting(result(['a'], ['x']))).toBeUndefined()
  expect(fitting(shops, { kind: 'line', x: 'shop', y: ['gone', 'share', 'note'] })).toEqual({ kind: 'line', x: 'shop', y: ['share'] })
  expect(fitting(shops, { kind: 'line', x: 'gone', y: ['share'] })).toEqual({ kind: 'bar', x: 'shop', y: ['bikes'] })
})
test('the axis has round steps around all values', () => {
  expect(ticks(0, 97)).toEqual([0, 20, 40, 60, 80, 100])
  expect(ticks(-3, 4)).toEqual([-4, -2, 0, 2, 4])
  expect(ticks(0, 0.3)).toEqual([0, 0.1, 0.2, 0.3])
  for (const [low, high] of [[-1.7e308, 1.7e308], [0, 5e-324], [1e15, 1e15 + 1], [1e12, 1e12 + 1], [0, 9007199254740993]] as const) {
    const steps = ticks(low, high)
    expect(steps.length).toBeGreaterThan(1)
    expect(steps.every(Number.isFinite)).toBe(true)
    expect(new Set(steps).size).toBe(steps.length)
  }
})
test('bars start at zero, and one value is enough', () => {
  const points = (...values: (string | null)[]) => pointsOf(result(['x', 'y'], ...values.map((v, i) => [String(i), v])), { kind: 'bar', x: 'x', y: ['y'] })
  expect(range(points('5', '7'), 'bar').low).toBe(0)
  expect(range(points('-5', '-7'), 'bar').high).toBe(0)
  expect(range(points('52', '58'), 'line').low).toBeGreaterThan(40)
  expect(range(points('0'), 'line')).toMatchObject({ low: 0, high: 1 })
  expect(range(points('7'), 'line').low).toBe(0)
  expect(range(points(null), 'bar')).toMatchObject({ low: 0, high: 1 })
  expect(range([], 'bar')).toMatchObject({ low: 0, high: 1 })
})
test('a line keeps the distance between dates, and sorts them', () => {
  const days = result(['day', 'n'], ['2026-01-05', '3'], ['2026-01-01', '1'], ['2026-01-02', null])
  const points = pointsOf(days, { kind: 'line', x: 'day', y: ['n'] })
  expect(points.map((p) => [p.label, p.at])).toEqual([['2026-01-01', 0], ['2026-01-02', 0.25], ['2026-01-05', 1]])
  expect(parts(points, 0)).toEqual([[0], [2]])
  expect(pointsOf(days, { kind: 'bar', x: 'day', y: ['n'] }).map((p) => p.label)).toEqual(['2026-01-05', '2026-01-01', '2026-01-02'])
  expect(pointsOf(result(['s', 'n'], ['b', '1'], [null, '2']), { kind: 'line', x: 's', y: ['n'] }).map((p) => [p.label, p.at])).toEqual([['b', 0.25], ['NULL', 0.75]])
  expect(toTime('2026-01-01 10:00:00.123456')).toBe(Date.UTC(2026, 0, 1, 10, 0, 0, 123))
  expect([toTime('2026-13-01'), toTime('soon'), toTime(null)]).toEqual([null, null, null])
})
