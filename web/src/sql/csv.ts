import { numeric } from './chart'

// A result as a CSV file: commas, UTF-8 and a header, as RFC 4180 has it.

/** Text that a spreadsheet would run as a formula. A number may begin with + or -. */
const formula = /^[=+\-@\t\r\n＝＋－＠]/
/** Where other settings than ours would begin a new cell in the middle of a text. */
const inside = /([;\t\r\n])([=+\-@＝＋－＠][^;\t\r\n]*)/g
function field(value: string | null) {
  if (value === null) return ''
  const start = formula.test(value) && !numeric.test(value) ? `'${value}` : value
  const safe = start.replace(inside, (all, between: string, rest: string) => (numeric.test(rest) ? all : `${between}'${rest}`))
  // Quotes tell an empty text from a missing one.
  return safe === '' || /[",;\t\r\n]/.test(safe) ? `"${safe.replaceAll('"', '""')}"` : safe
}
export function toCsv(columns: readonly string[], rows: readonly (readonly (string | null)[])[]) {
  return [columns, ...rows].map((row) => row.map(field).join(',') + '\r\n').join('')
}

/** A name for the file that every system accepts. */
export function fileName(name: string) {
  // eslint-disable-next-line no-control-regex
  const safe = name.replace(/[\\/:*?"<>|\u0000-\u001f\u007f\u200e\u200f\u202a-\u202e\u2066-\u2069]+/g, ' ').replace(/\s+/g, ' ').trim().replace(/^\.+|\.+$/g, '')
  return `${[...safe].slice(0, 100).join('').trim() || 'result'}.csv`
}
