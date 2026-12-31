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
  text: string
  file: FileCell
}
export interface Notebook {
  cells: Cell[]
  file: File
}

let keys = 0
const join = (text: unknown) => (Array.isArray(text) ? text.join('') : typeof text === 'string' ? text : '')

// Atob gives one character for each byte.
export const fromBase64 = (data: string) => new TextDecoder().decode(Uint8Array.from(atob(data), (c) => c.charCodeAt(0)))
export function toBase64(text: string) {
  let bytes = ''
  for (const byte of new TextEncoder().encode(text)) bytes += String.fromCharCode(byte)
  return btoa(bytes)
}

export function readNotebook(json: string): Notebook {
  const file = JSON.parse(json) as File
  return { file, cells: file.cells.map((cell) => ({ key: ++keys, text: join(cell.source), file: cell })) }
}

/** The file with the cells as they are now. A cell that wasn't touched stays exactly as it was. */
export function writeNotebook({ file, cells }: Notebook) {
  return JSON.stringify({ ...file, cells: cells.map((cell) => (cell.text === join(cell.file.source) ? cell.file : { ...cell.file, source: cell.text })) })
}

export function newCell(kind: 'code' | 'markdown', notebook: Notebook): Cell {
  const file: FileCell = { cell_type: kind, metadata: {}, source: '' }
  // Cells have IDs since version 4.5 of the format, and may not have one before.
  // This works without HTTPS too, unlike randomUUID.
  if ((notebook.file.nbformat_minor ?? 0) >= 5) file.id = [...crypto.getRandomValues(new Uint8Array(8))].map((b) => b.toString(16).padStart(2, '0')).join('')
  if (kind === 'code') Object.assign(file, { execution_count: null, outputs: [] })
  return { key: ++keys, text: '', file }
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
  return (cell.file.outputs ?? []).map((output) => {
    if (output.output_type === 'stream') return { text: join(output.text) }
    if (output.output_type === 'error') return { text: `${join(output.ename)}: ${join(output.evalue)}`, failed: true }
    const data = (output.data ?? {}) as Record<string, unknown>
    return 'text/plain' in data ? { text: join(data['text/plain']) } : { text: Object.keys(data).join(', '), hidden: true }
  })
}
