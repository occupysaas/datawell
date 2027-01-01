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

// The same limits as for what a cell shows when it runs.
const mostText = 1 << 20
const mostInAll = 8 << 20
const mostOutputs = 500

function read(one: unknown): Output {
  const from = (one && typeof one === 'object' ? one : {}) as Record<string, unknown>
  if (from.output_type === 'stream') return { kind: 'text', text: join(from.text) }
  if (from.output_type === 'error') return { kind: 'error', name: join(from.ename), message: join(from.evalue), trace: Array.isArray(from.traceback) ? from.traceback.filter((line) => typeof line === 'string').join('\n') : '' }
  const data = (from.data && typeof from.data === 'object' ? from.data : {}) as Record<string, unknown>
  for (const type of ['image/png', 'image/jpeg'] as const) if (type in data) return { kind: 'picture', type, data: join(data[type]).replace(/\s/g, '') }
  if ('text/html' in data) return { kind: 'html', html: join(data['text/html']) }
  if ('text/plain' in data) return { kind: 'text', text: join(data['text/plain']) }
  return { kind: 'dropped', name: Object.keys(data).join(', ').slice(0, 200) }
}

/** Output that is saved in the file. Anyone could have written it, so it gets no more trust than the rest. */
export function fromFile(file: FileCell): Output[] {
  const all: Output[] = []
  let [text, size] = [0, 0]
  for (const one of Array.isArray(file.outputs) ? file.outputs : []) {
    const out = read(one)
    const words = (out.text ?? '').length + (out.name ?? '').length + (out.message ?? '').length + (out.trace ?? '').length
    text += words
    size += words + (out.html ?? '').length + (out.data ?? '').length
    if (all.length >= mostOutputs || text > mostText || size > mostInAll) return [...all, { kind: 'dropped' }]
    all.push(out)
  }
  return all
}
