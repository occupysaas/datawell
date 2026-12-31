/** A table's name for SQL. Names come from the catalog, and can hold any sign but a dot. */
export const quoted = (parts: readonly string[]) => parts.map((part) => `\`${part.replaceAll('`', '``')}\``).join('.')

/** A date and time as Spark writes it, in UTC as DataWell asks for it, or nothing. */
export function sparkTime(text: string | null | undefined) {
  const found = /^(\d{4}-\d\d-\d\d) (\d\d:\d\d:\d\d(?:\.\d{1,3})?)/.exec(text ?? '')
  return found ? `${found[1]}T${found[2]}Z` : ''
}

const units = ['byte', 'kilobyte', 'megabyte', 'gigabyte', 'terabyte', 'petabyte'] as const
/** A size in the reader's language, such as 1.5 MB. */
export function readableSize(bytes: number, locale: string) {
  const step = bytes < 1 ? 0 : Math.min(units.length - 1, Math.floor(Math.log10(bytes) / 3))
  return new Intl.NumberFormat(locale, { style: 'unit', unit: units[step], maximumFractionDigits: 1 }).format(bytes / 1000 ** step)
}
