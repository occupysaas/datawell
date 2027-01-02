import { afterEach, expect, test, vi } from 'vitest'
import { deletedBefore } from './keep'

afterEach(() => { vi.unstubAllEnvs() })
const named = (now: string, days: number) => {
  const day = deletedBefore(new Date(now), days)
  return [day.getFullYear(), day.getMonth() + 1, day.getDate()].join('-')
}

test('no deleted run ended on the named day or later, also when the clocks change', () => {
  vi.stubEnv('TZ', 'America/New_York')
  expect(new Date('2026-11-02T12:00:00Z').getTimezoneOffset()).toBe(300)
  expect(named('2026-12-31T15:00:00', 30)).toBe('2026-12-2')
  expect(named('2026-11-02T23:45:00', 7)).toBe('2026-10-28') // an hour more since then
  expect(named('2027-03-15T00:10:00', 7)).toBe('2027-3-9') // an hour less
  for (let hour = 0; hour < 366 * 24; hour += 5) {
    const now = new Date(2026, 0, 1, hour)
    const day = deletedBefore(now, 7)
    expect(day.getTime()).toBeGreaterThanOrEqual(now.getTime() - 7 * 86_400_000)
    expect(day.getHours()).toBe(0)
  }
})
