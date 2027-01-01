import type { FileCell } from './notebook'
import type { Output, Result } from './running'

// Results on their way into the file and out of it, in the words of Jupyter's format.
const join = (text: unknown) => (Array.isArray(text) ? text.filter((line) => typeof line === 'string').join('') : typeof text === 'string' ? text : '')
const escape = (text: string) => text.replace(/[&<>]/g, (sign) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;' })[sign]!)
const lines = (rows: (string | null)[][]) => rows.map((row) => row.map((value) => value ?? 'NULL').join('\t')).join('\n')
const row = (values: (string | null)[], as: 'th' | 'td') => `<tr>${values.map((value) => `<${as}>${value === null ? '<i>NULL</i>' : escape(value)}</${as}>`).join('')}</tr>`
const show = (data: Record<string, string>) => ({ output_type: 'display_data', metadata: {}, data })
const print = (text: string) => ({ output_type: 'stream', name: 'stdout', text })

function toFile(one: Output): Record<string, unknown> {
  switch (one.kind) {
    case 'error': return { output_type: 'error', ename: one.name ?? '', evalue: one.message ?? '', traceback: one.trace ? [one.trace] : [] }
    case 'picture': return show({ [one.type ?? '']: one.data ?? '' })
    case 'html': return show({ 'text/html': one.html ?? '', ...(one.text && { 'text/plain': one.text }) })
    case 'packages': return print(lines((one.packages ?? []).map((p) => [p.name, p.version, p.licence])) + '\n')
    case 'table': {
      const names = (one.columns ?? []).map((column) => column.name)
      const rows = one.rows ?? []
      const html = `<table><thead>${row(names, 'th')}</thead><tbody>${rows.map((values) => row(values, 'td')).join('')}</tbody></table>`
      const text = lines([names, ...rows])
      // Whoever reads the file has to know that this isn't everything.
      return show({ 'text/html': html + (one.more ? '<p>…</p>' : ''), 'text/plain': text + (one.more ? '\n…' : '') })
    }
    case 'dropped': return print('…\n')
    default: return print(one.text ?? '')
  }
}

/** Whether a result is whole and belongs to this text, so that it can go into the file. */
export const fits = (text: string, result?: Result) => !!result && result.run.text === text && !result.run.cleared
  && ['SUCCEEDED', 'FAILED', 'INTERRUPTED'].includes(result.run.state) && result.outputs.length >= result.run.outputs

export const withResult = (file: FileCell, { run, outputs }: Result): FileCell => ({ ...file, execution_count: run.number ?? null, outputs: outputs.map(toFile) })

// About the limits for what a cell shows when it runs. They keep the page usable. The server
// counts some signs as longer, so what it let through always fits here.
const mostText = 1 << 20
const mostInAll = 8 << 20
const mostOutputs = 500

const isText = (value: unknown): value is string | string[] => typeof value === 'string' || (Array.isArray(value) && value.every((line) => typeof line === 'string'))

function read(one: unknown): Output {
  const from = (one && typeof one === 'object' ? one : {}) as Record<string, unknown>
  const broken = (name: unknown): Output => ({ kind: 'dropped', name: typeof name === 'string' ? name.slice(0, 200) : '' })
  if (from.output_type === 'stream') return isText(from.text) ? { kind: 'text', text: join(from.text) } : broken('stream')
  if (from.output_type === 'error') {
    const { ename = '', evalue = '', traceback = [] } = from
    return isText(ename) && isText(evalue) && Array.isArray(traceback) && isText(traceback) ? { kind: 'error', name: join(ename), message: join(evalue), trace: traceback.join('\n') } : broken('error')
  }
  const data = (from.data && typeof from.data === 'object' ? from.data : {}) as Record<string, unknown>
  for (const type of ['image/png', 'image/jpeg', 'text/html', 'text/plain'] as const) {
    const value = data[type]
    if (value === undefined) continue
    if (!isText(value)) return broken(type)
    if (type === 'text/html') return { kind: 'html', html: join(value) }
    return type === 'text/plain' ? { kind: 'text', text: join(value) } : { kind: 'picture', type, data: join(value).replace(/\s/g, '') }
  }
  return broken(Object.keys(data).join(', ') || from.output_type)
}

/** Output that is saved in the file. Anyone could have written it, so it gets no more trust than the rest. */
export function fromFile(file: FileCell): Output[] {
  const all: Output[] = []
  const bytes = (words: string) => new TextEncoder().encode(words).length
  let [text, size] = [0, 0]
  for (const one of Array.isArray(file.outputs) ? file.outputs : []) {
    const out = read(one)
    text += bytes((out.text ?? '') + (out.name ?? '') + (out.message ?? '') + (out.trace ?? ''))
    size += bytes(JSON.stringify(out))
    if (all.length >= mostOutputs || text > mostText || size > mostInAll) return [...all, { kind: 'dropped' }]
    all.push(out)
  }
  return all
}
