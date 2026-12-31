import { CompletionContext, type CompletionResult } from '@codemirror/autocomplete'
import { sql } from '@codemirror/lang-sql'
import { EditorState } from '@codemirror/state'
import { expect, test } from 'vitest'
import { catalogNames, placeAt, tablesIn } from './complete'

const catalog: Record<string, string[]> = { '': ['main', 'my data'], main: ['shop'], 'main.shop': ['bikes', 'Stock 2'], 'main.shop.bikes': ['id', 'price €'], 'my data': ['a`b'] }
function site() {
  const asked: string[] = []
  const names = catalogNames(async (path) => {
    asked.push(path.join('.'))
    const found = catalog[path.join('.')]
    if (!found) throw new Error()
    return found
  })
  async function suggest(text: string, explicit = false) {
    const pos = text.includes('|') ? text.indexOf('|') : text.length
    const state = EditorState.create({ doc: text.replace('|', ''), extensions: sql() })
    const got = await names.source(new CompletionContext(state, pos, explicit)) as CompletionResult | null
    return got && { from: got.from, insert: got.options.map((o) => o.apply) }
  }
  return { asked, suggest, forget: names.forget }
}

test('it knows which name is being written', () => {
  expect(placeAt('SELECT * FROM main.sh')).toEqual({ path: ['main'], word: 'sh', from: 19 })
  expect(placeAt('FROM `my data`.`a``b`.`Sto')).toEqual({ path: ['my data', 'a`b'], word: '`Sto', from: 22 })
  expect(placeAt('SELECT ')).toEqual({ path: [], word: '', from: 7 })
  expect(placeAt('')).toEqual({ path: [], word: '', from: 0 })
})
test('it finds tables and what they are called, but not in comments and text', () => {
  const found = tablesIn("SELECT 'from a.b.c' -- from d.e.f\nFROM main.shop.bikes AS b JOIN main.shop.`Stock 2` WHERE /* join g.h.i */ 1")
  expect([...found]).toEqual([['bikes', ['main', 'shop', 'bikes']], ['b', ['main', 'shop', 'bikes']], ['stock 2', ['main', 'shop', 'Stock 2']]])
})
test('names come from the catalog, one level at a time', async () => {
  const { suggest, asked } = site()
  expect(await suggest('SELECT * FROM m')).toEqual({ from: 14, insert: ['main', '`my data`'] })
  expect(await suggest('SELECT * FROM main.')).toEqual({ from: 19, insert: ['shop'] })
  expect(await suggest('SELECT * FROM main.shop.S')).toEqual({ from: 24, insert: ['bikes', '`Stock 2`'] })
  expect(await suggest('SELECT * FROM `my data`.`a')).toEqual({ from: 24, insert: ['`a``b`'] })
  expect(await suggest('SELECT b.| FROM main.shop.bikes b')).toEqual({ from: 9, insert: ['id', '`price €`'] })
  expect((await suggest('SELECT i| FROM main.shop.bikes'))?.insert).toEqual(['main', '`my data`', 'id', '`price €`'])
  expect(asked).toEqual(['', 'main', 'main.shop', 'my data', 'main.shop.bikes']) // each once
})
test('it stays quiet where a name makes no sense', async () => {
  const { suggest, asked } = site()
  for (const text of ['', 'SELECT ', "SELECT 'ma", '-- ma', '/* ma', 'SELECT 12', 'a.b.c.d.e']) expect(await suggest(text)).toBeNull()
  expect(asked).toEqual([])
  expect((await suggest('SELECT ', true))?.insert).toEqual(['main', '`my data`'])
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
