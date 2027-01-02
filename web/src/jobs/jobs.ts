export const manages = (level: string) => level === 'CAN_MANAGE' || level === 'IS_OWNER'
export const starts = (level: string) => manages(level) || level === 'CAN_MANAGE_RUN'

const aliases: Record<string, string> = {
  waiting: 'WAITING', failed: 'FAILED', on_failure: 'FAILED', on_success: 'SUCCESS',
  USER_CANCELED: 'CANCELED', RUN_EXECUTION_ERROR: 'FAILED', CLIENT_ERROR: 'FAILED',
  SKIPPED: 'EXCLUDED', TERMINATED: 'ALL_DONE',
  MAX_CONCURRENT_RUNS_REACHED: 'MAXIMUM_CONCURRENT_RUNS_REACHED',
  MAX_CONCURRENT_RUNS_EXCEEDED: 'MAXIMUM_CONCURRENT_RUNS_REACHED',
}

export function state(value: string, t: (key: string) => string) {
  const key = 'jobs.' + (Object.hasOwn(aliases, value) ? aliases[value] : value)
  const words = t(key)
  return words === key ? value : words
}

/** The browser's time zone, for what has none of its own. */
export const here = () => Intl.DateTimeFormat().resolvedOptions().timeZone

export function nextTime(next: string, zone: string, locale: string) {
  return new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short', timeZone: zone }).format(new Date(next))
}

export function duration(start: string, end: string, locale: string) {
  const seconds = (Date.parse(end) - Date.parse(start)) / 1000
  const unit = seconds < 60 ? 'second' : seconds < 3600 ? 'minute' : 'hour'
  return new Intl.NumberFormat(locale, { style: 'unit', unit, maximumFractionDigits: 1 })
    .format(seconds / (unit === 'second' ? 1 : unit === 'minute' ? 60 : 3600))
}
