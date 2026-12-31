import { CompletionContext, type CompletionResult } from '@codemirror/autocomplete'
import { sql } from '@codemirror/lang-sql'
import { EditorState } from '@codemirror/state'
import { EditorView } from '@codemirror/view'
import { expect, test, vi } from 'vitest'
import { catalogNames, placeAt, tablesIn } from './complete'

const catalog: Record<string, string[]> = { '': ['main', 'my data'], main: ['shop'], 'main.shop': ['bikes', 'Stock 2'], 'main.shop.bikes': ['id', 'price €', 'null'], 'my data': ['a`b'] }
function site() {
  const asked: string[] = []
  const names = catalogNames(async (path) => {
    asked.push(path.join('.'))
    const found = catalog[path.join('.')]
    if (!found) throw new Error()
    return found
  })
  /** The text after someone takes the suggestion `label`, with | for the cursor. */
  async function take(text: string, label: string) {
    const pos = text.indexOf('|')
    const view = new EditorView({ doc: text.replace('|', ''), selection: { anchor: pos }, extensions: sql() })
    const got = await names.source(new CompletionContext(view.state, pos, true)) as CompletionResult
    const one = got.options.find((o) => o.displayLabel === label)!
    ;(one.apply as (...all: unknown[]) => void)(view, one, got.from, pos)
    const { doc, selection } = view.state
    view.destroy()
    return `${doc.sliceString(0, selection.main.head)}|${doc.sliceString(selection.main.head)}`
  }
  async function suggest(text: string, explicit = false) {
    const pos = text.includes('|') ? text.indexOf('|') : text.length
    const state = EditorState.create({ doc: text.replace('|', ''), extensions: sql() })
    const got = await names.source(new CompletionContext(state, pos, explicit)) as CompletionResult | null
    return got && { from: got.from, names: got.options.map((o) => o.displayLabel) }
  }
  return { asked, names, suggest, take, forget: names.forget }
}

test('it knows which name is being written', () => {
  expect(placeAt('SELECT * FROM main.sh')).toEqual({ path: ['main'], word: 'sh', from: 19 })
  expect(placeAt('FROM `my data`.`a``b`.`Sto')).toEqual({ path: ['my data', 'a`b'], word: '`Sto', from: 22 })
  expect(placeAt('SELECT ')).toEqual({ path: [], word: '', from: 7 })
  expect(placeAt('SELECT `foo` FROM m')).toEqual({ path: [], word: 'm', from: 18 })
  expect(placeAt('SELECT `a``b')).toEqual({ path: [], word: '`a``b', from: 7 })
  for (const text of ['SELECT `foo`', 'SELECT 1.', 'f(x).a']) expect(placeAt(text)).toBeNull()
  expect(placeAt('')).toEqual({ path: [], word: '', from: 0 })
})
test('it finds tables and what they are called, but not in comments and text', () => {
  const found = tablesIn("SELECT 'from a.b.c' -- from d.e.f\nFROM main.shop.bikes AS b JOIN main.shop.`Stock 2` WHERE /* join g.h.i */ 1")
  expect([...found]).toEqual([['bikes', ['main', 'shop', 'bikes']], ['b', ['main', 'shop', 'bikes']], ['stock 2', ['main', 'shop', 'Stock 2']]])
})
test('names come from the catalog, one level at a time', async () => {
  const { suggest, asked } = site()
  expect(await suggest('SELECT * FROM m')).toEqual({ from: 14, names: ['main', 'my data'] })
  expect(await suggest('SELECT * FROM main.')).toEqual({ from: 19, names: ['shop'] })
  expect(await suggest('SELECT * FROM main.shop.S')).toEqual({ from: 24, names: ['bikes', 'Stock 2'] })
  expect(await suggest('SELECT * FROM `my data`.`a')).toEqual({ from: 24, names: ['a`b'] })
  expect(await suggest('SELECT b.| FROM main.shop.bikes b')).toEqual({ from: 9, names: ['id', 'price €', 'null'] })
  expect((await suggest('SELECT i| FROM main.shop.bikes'))?.names).toEqual(['main', 'my data', 'id', 'price €', 'null'])
  expect(asked).toEqual(['', 'main', 'main.shop', 'my data', 'main.shop.bikes']) // each once
})
test('it stays quiet where a name makes no sense', async () => {
  const { suggest, asked } = site()
  for (const text of ['', 'SELECT ', "SELECT 'ma", '-- ma', '/* ma', 'SELECT 12', 'a.b.c.d.e']) expect(await suggest(text)).toBeNull()
  expect(asked).toEqual([])
  expect((await suggest('SELECT ', true))?.names).toEqual(['main', 'my data'])
})
test('it leaves a selection alone', async () => {
  const state = EditorState.create({ doc: 'SELECT m FROM main.shop.bikes', selection: { anchor: 29, head: 8 }, extensions: sql() })
  expect(await site().names.source(new CompletionContext(state, 8, true))).toBeNull()
})
test('a failure and a change are asked for again', async () => {
  const { suggest, asked, forget } = site()
  expect(await suggest('FROM nothing.a')).toBeNull()
  expect(await suggest('FROM nothing.ab')).toBeNull()
  expect(asked).toEqual(['nothing', 'nothing'])
  await suggest('FROM main.')
  forget()
  await suggest('FROM main.')
  expect(asked).toEqual(['nothing', 'nothing', 'main', 'main'])
})
test('every table of a join is found', () => {
  const found = tablesIn('SELECT * FROM a.b.one JOIN a.b.two t ON 1 LEFT JOIN `x y`.b.`on` AS `left`, a.b.four f, a.b.five WHERE 1')
  expect([...found.keys()]).toEqual(['one', 'two', 't', 'on', 'left', 'four', 'f', 'five'])
})
test('it puts a whole name in place, with backticks where SQL needs them', async () => {
  const { take } = site()
  expect(await take('SELECT nu| FROM main.shop.bikes', 'null')).toBe('SELECT `null`| FROM main.shop.bikes')
  expect(await take('FROM main.shop.`bi|`', 'bikes')).toBe('FROM main.shop.`bikes`|')
  expect(await take('FROM main.shop.`bi| WHERE `x`', 'bikes')).toBe('FROM main.shop.`bikes`| WHERE `x`')
  // It never deletes more than the word, because the rest can be a part of the query.
  expect(await take('FROM main.shop.`bi| WHERE id = 1 -- `', 'bikes')).toBe('FROM main.shop.`bikes`| WHERE id = 1 -- `')
  expect(await take('FROM main.shop.`bi| old`', 'bikes')).toBe('FROM main.shop.`bikes`| old`')
  expect(await take('FROM main.shop.bi|kes b', 'Stock 2')).toBe('FROM main.shop.`Stock 2`| b')
  expect(await take('FROM `my data`.|', 'a`b')).toBe('FROM `my data`.`a``b`|')
})
test('a list is not used for long, and not after it was forgotten', async () => {
  vi.useFakeTimers()
  try {
    const { suggest, asked, forget } = site()
    await suggest('FROM main.')
    vi.advanceTimersByTime(31_000)
    await suggest('FROM main.')
    expect(asked).toEqual(['main', 'main'])
    const late = suggest('FROM main.shop.')
    forget()
    expect(await late).toBeNull()
  } finally {
    vi.useRealTimers()
  }
})
test('loading stops when something else is needed', async () => {
  const still: (() => boolean)[] = []
  const names = catalogNames((_, wanted) => { still.push(wanted); return Promise.resolve(['a']) })
  const ask = (doc: string) => names.source(new CompletionContext(EditorState.create({ doc, extensions: sql() }), doc.length, false))
  await ask('FROM main.shop.')
  await ask('FROM main.shop.b')
  expect(still.map((wanted) => wanted())).toEqual([true])
  await ask('FROM main.other.')
  expect(still.map((wanted) => wanted())).toEqual([false, true])
  names.forget()
  expect(still.map((wanted) => wanted())).toEqual([false, false])
})
test('odd and very long texts are read once', () => {
  // Trying every start of the long word would take minutes.
  const long = 'a'.repeat(300_000)
  expect(placeAt(`${long} `)).toEqual({ path: [], word: '', from: 300_001 })
  expect(placeAt('a.'.repeat(150_000))).toBeNull()
  expect(tablesIn(`${'`'.repeat(100_001)} ${'/*'.repeat(100_000)}`).size).toBe(0)
})
