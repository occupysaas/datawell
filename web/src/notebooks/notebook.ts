import type { Schemas } from '../api/client'

export type Language = Schemas['WorkspaceLanguage']
/** What a cell is written in. SHELL and OTHER are for lines such as %sh and %run. */
export type CellLanguage = Language | 'MARKDOWN' | 'SHELL' | 'OTHER'

/** A cell as it is in the file. Fields that DataWell doesn't know are kept. */
interface FileCell {
  cell_type: string
  source?: string | string[]
  outputs?: Record<string, unknown>[]
  [field: string]: unknown
}
interface File {
  nbformat_minor?: number
  cells: FileCell[]
  [field: string]: unknown
}
export interface Cell {
  /** Only for the page: the file's own IDs can be missing. */
  key: number
  /** Its name for the server: the file's own, or one that only this page knows. */
  id: string
  text: string
  file: FileCell
}
export interface Notebook {
  cells: Cell[]
  file: File
}

let keys = 0
/** Differs each time the page is loaded, and never looks like an ID of a file. */
const page = `page.${[...crypto.getRandomValues(new Uint8Array(8))].map((b) => b.toString(16).padStart(2, '0')).join('')}`
const join = (text: unknown) => (Array.isArray(text) ? text.join('') : typeof text === 'string' ? text : '')

// Atob gives one character for each byte.
export const fromBase64 = (data: string) => new TextDecoder().decode(Uint8Array.from(atob(data), (c) => c.charCodeAt(0)))
export function toBase64(text: string) {
  let bytes = ''
  for (const byte of new TextEncoder().encode(text)) bytes += String.fromCharCode(byte)
  return btoa(bytes)
}

function cellOf(file: FileCell, id: string): Cell {
  const key = ++keys
  return { key, id: id || `${page}.${key}`, text: join(file.source), file }
}

export function readNotebook(json: string): Notebook {
  const file = JSON.parse(json) as File
  const ids = file.cells.map(({ id }) => (typeof id === 'string' && /^[\w-]{1,64}$/.test(id) ? id : ''))
  const times = new Map<string, number>()
  for (const id of ids) times.set(id, (times.get(id) ?? 0) + 1)
  // An ID that is there twice never counts, also after one of the two is deleted.
  return { file, cells: file.cells.map((cell, i) => cellOf(cell, times.get(ids[i]!) === 1 ? ids[i]! : '')) }
}

const touched = (cell: Cell) => cell.text !== join(cell.file.source)

/** A cell as the file has it now. One that wasn't touched stays exactly as it was. The
 * output of one that was goes, because another text made it. */
export function writeCell(cell: Cell): FileCell {
  if (!touched(cell)) return cell.file
  return { ...cell.file, source: cell.text, ...(cell.file.cell_type === 'code' && { outputs: [], execution_count: null }) }
}
export const writeNotebook = ({ file, cells }: Notebook) => JSON.stringify({ ...file, cells: cells.map(writeCell) })

/** Whether the server can find this cell's results after the notebook was opened again. */
export const lasting = (cell: Cell) => !cell.id.startsWith('page.')

// The escape sign is what begins a colour in a terminal.
const colours = new RegExp(`${String.fromCharCode(27)}\\[[0-9;?]*[ -/]*[@-~]`, 'g')
/** Text without the colours of a terminal. */
export const plain = (text: string) => text.replace(colours, '')

export function newCell(kind: 'code' | 'markdown', notebook: Notebook): Cell {
  const file: FileCell = { cell_type: kind, metadata: {}, source: '' }
  // Cells have IDs since version 4.5 of the format, and may not have one before.
  // This works without HTTPS too, unlike randomUUID.
  if ((notebook.file.nbformat_minor ?? 0) >= 5) file.id = [...crypto.getRandomValues(new Uint8Array(8))].map((b) => b.toString(16).padStart(2, '0')).join('')
  if (kind === 'code') Object.assign(file, { execution_count: null, outputs: [] })
  return cellOf(file, typeof file.id === 'string' ? file.id : '')
}

const markers: Record<string, CellLanguage> = { '%python': 'PYTHON', '%sql': 'SQL', '%scala': 'SCALA', '%r': 'R', '%md': 'MARKDOWN', '%sh': 'SHELL' }
/** The language of a cell: its first line can name another one than the notebook's. */
export function languageOf(cell: Cell, notebook: Language): CellLanguage {
  if (cell.file.cell_type === 'markdown') return 'MARKDOWN'
  if (cell.file.cell_type !== 'code') return 'OTHER'
  const marker = /^\s*(%[\w-]+)/.exec(cell.text)?.[1]
  return marker ? markers[marker.toLowerCase()] ?? 'OTHER' : notebook
}

/** Saved output as text. HTML, pictures and scripts are only named, never shown. */
export function outputs(cell: Cell): { text: string; hidden?: boolean; failed?: boolean }[] {
  if (touched(cell)) return []
  return (cell.file.outputs ?? []).map((output) => {
    if (output.output_type === 'stream') return { text: plain(join(output.text)) }
    if (output.output_type === 'error') return { text: `${join(output.ename)}: ${join(output.evalue)}`, failed: true }
    const data = (output.data ?? {}) as Record<string, unknown>
    return 'text/plain' in data ? { text: plain(join(data['text/plain'])) } : { text: Object.keys(data).join(', '), hidden: true }
  })
}
