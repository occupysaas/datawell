import type { FileCell } from './notebook'
import type { Output, Result } from './running'

// Results on their way into the file and out of it, in the words of Jupyter's format.
const join = (text: unknown) => (Array.isArray(text) ? text.join('') : typeof text === 'string' ? text : '')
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

/** Output that is saved in the file. Anyone could have written it, so it gets no more trust than the rest. */
export function fromFile(file: FileCell): Output[] {
  return (Array.isArray(file.outputs) ? file.outputs : []).map((one): Output => {
    if (one.output_type === 'stream') return { kind: 'text', text: join(one.text) }
    if (one.output_type === 'error') return { kind: 'error', name: join(one.ename), message: join(one.evalue), trace: Array.isArray(one.traceback) ? one.traceback.join('\n') : '' }
    const data = (one.data && typeof one.data === 'object' ? one.data : {}) as Record<string, unknown>
    for (const type of ['image/png', 'image/jpeg'] as const) if (type in data) return { kind: 'picture', type, data: join(data[type]).replace(/\s/g, '') }
    if ('text/html' in data) return { kind: 'html', html: join(data['text/html']) }
    if ('text/plain' in data) return { kind: 'text', text: join(data['text/plain']) }
    return { kind: 'dropped', name: Object.keys(data).join(', ').slice(0, 200) }
  })
}
