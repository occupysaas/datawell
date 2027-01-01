import { expect, test } from 'vitest'
import { clean, type Part } from './html'
import { pictureBytes, pictureSize } from './picture'
import type { Result } from './running'
import { fits, fromFile, withResult } from './saved'

const allowed = new Set('table caption thead tbody tfoot tr th td h3 h4 h5 h6 ul ol li p br hr pre blockquote dl dt dd b strong i em u s sub sup small code div'.split(' '))
function check(parts: Part[]) {
  for (const part of parts) {
    expect(Object.keys(part).filter((key) => !['as', 'text', 'parts', 'across', 'down'].includes(key))).toEqual([])
    if (part.as) expect(allowed).toContain(part.as)
    check(part.parts ?? [])
  }
}
const words = (parts: Part[]): string => parts.map((part) => (part.text ?? '') + words(part.parts ?? [])).join('')

test('only known elements come through, without their attributes', () => {
  const { parts, left } = clean('<div onclick="x()"><style>td{}</style><table border=1 class=x style="position:fixed"><tr><th colspan=2 rowspan="x" onload=a>A</th></tr></table><h1 id=app>B</h1><a href="javascript:x()">C</a></div>')
  check(parts)
  expect(parts).toEqual([{ as: 'div', parts: [
    { as: 'table', parts: [{ as: 'tbody', parts: [{ as: 'tr', parts: [{ as: 'th', parts: [{ text: 'A' }], across: 2 }] }] }] },
    { as: 'h3', parts: [{ text: 'B' }] }, { text: 'C' },
  ] }])
  expect(left).toEqual(['a'])
})

test('what could run or load something leaves with all that is in it', () => {
  const { parts, left } = clean('a<script>bad()</script><svg><p>bad</p></svg><math><mtext><img src=x onerror=bad()></mtext></math><iframe srcdoc="bad"></iframe><form><p>bad</p></form><img src=x onerror=bad()><x-bad>bad</x-bad><noscript><p title="</noscript><img src=x onerror=bad()>"></noscript><template><p>bad</p></template>b')
  check(parts)
  expect(words(parts)).not.toContain('bad()')
  expect(words(parts.slice(0, 1))).toBe('a')
  expect(left).toEqual(expect.arrayContaining(['form', 'iframe', 'img', 'math', 'script', 'svg', 'x-bad']))
})

test('depth and size have an end', () => {
  const deep = clean('<b><ul><li>'.repeat(300) + 'x')
  check(deep.parts)
  expect(deep.left).toContain('…')
  expect(clean('<br>'.repeat(60_000)).left).toContain('…')
})

const png = (width: number, height: number) => {
  const bytes = new Uint8Array(24)
  const view = new DataView(bytes.buffer)
  view.setUint32(0, 0x89504e47); view.setUint32(4, 0x0d0a1a0a); view.setUint32(8, 13); view.setUint32(12, 0x49484452)
  view.setUint32(16, width); view.setUint32(20, height)
  return bytes
}
const base64 = (bytes: Uint8Array) => btoa(String.fromCharCode(...bytes))

test('a picture is measured before it is opened', () => {
  expect(pictureSize(png(3, 4))).toEqual({ type: 'image/png', width: 3, height: 4 })
  const jpeg = [0xff, 0xd8, 0xff, 0xe0, 0, 4, 1, 2, 0xff, 0xff, 0xc2, 0, 17, 8, 0, 5, 0, 6, 3]
  expect(pictureSize(new Uint8Array(jpeg))).toEqual({ type: 'image/jpeg', width: 6, height: 5 })
  for (const end of jpeg.keys()) expect(() => pictureSize(new Uint8Array(jpeg.slice(0, end)))).not.toThrow()
  expect(pictureBytes(base64(png(3, 4)), 'image/png')).toHaveLength(24)
  expect(pictureBytes(base64(png(3, 4)), 'image/jpeg')).toBeUndefined()
  expect(pictureBytes(base64(png(100_000, 100_000)), 'image/png')).toBeUndefined()
})

test('results go into the file and come back as they were', () => {
  const run = { run_id: 1, session_id: '', cell: 'a', language: 'PYTHON', text: 'x', state: 'SUCCEEDED' as const, number: 4, cleared: false, outputs: 4 }
  const result: Result = { run, next: 4, outputs: [
    { kind: 'text', text: '1\n' }, { kind: 'error', name: 'E', message: 'm', trace: 't' }, { kind: 'picture', type: 'image/png', data: 'AA==' },
    { kind: 'table', columns: [{ name: '<a>', type: 'int' }], rows: [['<script>x</script>'], [null]], more: true },
  ] }
  const file = withResult({ cell_type: 'code', source: 'x' }, result)
  expect(file.execution_count).toBe(4)
  const back = fromFile(file)
  expect(back.slice(0, 3)).toEqual(result.outputs.slice(0, 3))
  const table = clean(back[3]!.html!)
  expect(table.left).toEqual([])
  expect(words(table.parts)).toBe('<a><script>x</script>NULL…')
  expect(fits('x', result)).toBe(true)
  expect(fits('y', result)).toBe(false)
  expect(fits('x', { ...result, outputs: [] })).toBe(false)
  expect(fits('x', { ...result, run: { ...run, state: 'RUNNING' } })).toBe(false)
  expect(fits('x', { ...result, run: { ...run, cleared: true } })).toBe(false)
})

test('what stands first in the output is named too', () => {
  expect(clean('<script>bad()</script>')).toEqual({ parts: [], left: ['script'] })
})

test('broken and endless output of a file is no problem', () => {
  const read = (outputs: unknown) => fromFile({ cell_type: 'code', outputs } as never)
  expect(read([null, 1, 'x', {}, { output_type: 'stream', text: [1, 'a', null] }, { output_type: 'stream', text: {} }, { output_type: 'error', traceback: [{}] }, { data: { 'text/html': [{ toString: 1 }] } }]).every((one) => one.kind === 'dropped')).toBe(true)
  expect(read([{ output_type: 'error' }])).toEqual([{ kind: 'error', name: '', message: '', trace: '' }])
  expect(read([{ output_type: 'stream', text: '€'.repeat(500_000) }])).toEqual([{ kind: 'dropped' }]) // three bytes each
  expect(read({})).toEqual([])
  const stream = (size: number) => ({ output_type: 'stream', text: 'x'.repeat(size) })
  expect(read([stream(1 << 20), stream(1)]).map((one) => one.kind)).toEqual(['text', 'dropped'])
  expect(read([{ data: { 'text/html': 'x'.repeat(9 << 20) } }])).toEqual([{ kind: 'dropped' }])
  expect(read(Array.from({ length: 600 }, () => stream(1)))).toHaveLength(501)
})
