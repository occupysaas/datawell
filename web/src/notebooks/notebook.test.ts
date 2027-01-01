import { expect, test } from 'vitest'
import { readMarkdown } from './markdown'
import { fromBase64, languageOf, lasting, newCell, outputs, plain, readNotebook, toBase64, writeCell, writeNotebook } from './notebook'

const file = {
  nbformat: 4, nbformat_minor: 5, metadata: { custom: { kept: true } },
  cells: [
    { cell_type: 'markdown', id: 'a', metadata: {}, source: ['# Sales\n', 'text'], attachments: { x: 1 } },
    { cell_type: 'code', id: 'b', metadata: { unknown: 1 }, execution_count: 3, source: '%sql\nSELECT 1', outputs: [
      { output_type: 'stream', name: 'stdout', text: ['a\n', 'b'] },
      { output_type: 'display_data', data: { 'text/html': '<script>alert(1)</script>' } },
      { output_type: 'error', ename: 'ValueError', evalue: 'no', traceback: [] },
    ] },
  ],
}

test('a notebook that nobody changed stays exactly the same', () => {
  expect(writeNotebook(readNotebook(JSON.stringify(file)))).toBe(JSON.stringify(file))
})

test('changing, moving and adding cells keeps everything else', () => {
  const notebook = readNotebook(JSON.stringify(file))
  notebook.cells[1]!.text = '%sql\nSELECT 2'
  notebook.cells.reverse()
  notebook.cells.push(newCell('code', notebook))
  const now = JSON.parse(writeNotebook(notebook))
  expect(now.cells.slice(0, 2)).toEqual([{ ...file.cells[1], source: '%sql\nSELECT 2', outputs: [], execution_count: null }, file.cells[0]])
  expect(outputs(notebook.cells[0]!)).toEqual([])
  expect(now.cells[2]).toMatchObject({ cell_type: 'code', source: '', outputs: [], execution_count: null, id: expect.stringMatching(/^[0-9a-f]{16}$/) })
  expect(now.metadata).toEqual(file.metadata)
  notebook.file.nbformat_minor = 4
  expect(newCell('markdown', notebook).file).not.toHaveProperty('id')
})

test('a cell keeps its name only if the file gives it one of its own', () => {
  const cells = ['a', 'b', 'b', undefined].map((id) => ({ cell_type: 'code', id, source: '' }))
  const notebook = readNotebook(JSON.stringify({ cells }))
  const ids = notebook.cells.map((cell) => cell.id)
  expect(notebook.cells.map(lasting)).toEqual([true, false, false, false])
  expect(new Set(ids).size).toBe(4)
  // The one that stays doesn't take over the results of the other.
  notebook.cells.splice(1, 1)
  expect(notebook.cells.map((cell) => cell.id)).toEqual([ids[0], ids[2], ids[3]])
})

test('the colours of a terminal are left out', () => {
  expect(plain('\u001b[1;31mred\u001b[0m [1m')).toBe('red [1m')
})

test('text survives base64', () => {
  const text = 'שלום, Grüße 🙂\u0000'
  expect(fromBase64(toBase64(text))).toBe(text)
})

test('the first line can name another language', () => {
  const { cells } = readNotebook(JSON.stringify(file))
  expect(cells.map((cell) => languageOf(cell, 'PYTHON'))).toEqual(['MARKDOWN', 'SQL'])
  expect(['x = 1', '%r\nx', '%sh ls', '%run ./other'].map((text) => languageOf({ ...cells[1]!, text }, 'PYTHON'))).toEqual(['PYTHON', 'R', 'SHELL', 'OTHER'])
})

test('saved output is read as data', () => {
  expect(outputs(readNotebook(JSON.stringify(file)).cells[1]!)).toEqual([
    { kind: 'text', text: 'a\nb' }, { kind: 'html', html: '<script>alert(1)</script>' }, { kind: 'error', name: 'ValueError', message: 'no', trace: '' },
  ])
})

test('Markdown becomes text in known elements, never HTML', () => {
  expect(readMarkdown('# Big\nOne **two**\n`x`\n\n- a\n- b\n1. c\n```\n# no heading\n```\n<img src=x>')).toEqual([
    { as: 'h3', parts: [{ text: 'Big' }] },
    { as: 'p', parts: [{ text: 'One ' }, { text: 'two', as: 'strong' }, { text: ' ' }, { text: 'x', as: 'code' }] },
    { as: 'ul', items: [[{ text: 'a' }], [{ text: 'b' }]] },
    { as: 'ol', items: [[{ text: 'c' }]] },
    { as: 'pre', text: '# no heading' },
    { as: 'p', parts: [{ text: '<img src=x>' }] },
  ])
})

test('old output does not come back with an old text', () => {
  const cell = readNotebook(JSON.stringify(file)).cells[1]!
  const before = cell.text
  cell.text = 'x'
  cell.file = writeCell(cell) // as after saving
  cell.text = before
  expect(writeCell(cell)).toMatchObject({ source: before, outputs: [], execution_count: null })
  expect(outputs(cell)).toEqual([])
})
