import { completionStatus, ifNotIn, insertCompletionText, pickedCompletion, type Completion, type CompletionSource } from '@codemirror/autocomplete'
import type { EditorView } from '@codemirror/view'
import { compatible } from '../api/client'

// Names from the catalog while someone writes SQL. The server only lists what this
// person may see, and each list loads when it is needed.

type Token = { kind: 'name' | 'other'; value: string; from: number; to: number; quoted?: boolean; closed?: boolean }
/** The names and signs of a text, without comments. It reads every character once, however odd the text is. */
function tokensOf(text: string) {
  const found: Token[] = []
  const word = /[\p{L}\p{N}_]+/uy
  const past = (end: string, from: number) => { const at = text.indexOf(end, from); return at < 0 ? text.length : at + end.length }
  for (let at = 0; at < text.length;) {
    const [from, sign] = [at, text[at]!]
    if (text.startsWith('--', at)) at = past('\n', at)
    else if (text.startsWith('/*', at)) at = past('*/', at + 2)
    else if (sign === "'" || sign === '"') {
      for (at++; at < text.length && text[at] !== sign; at++) if (text[at] === '\\') at++
      at = Math.min(at + 1, text.length)
      found.push({ kind: 'other', value: sign, from, to: at })
    } else if (sign === '`') {
      let closed = false
      // Two backticks are one that belongs to the name. A name ends with its line.
      for (at++; at < text.length && text[at] !== '\n' && !closed; at++) {
        if (text[at] !== '`') continue
        if (text[at + 1] === '`') at++
        else closed = true
      }
      found.push({ kind: 'name', value: text.slice(from + 1, closed ? at - 1 : at).replaceAll('``', '`'), from, to: at, quoted: true, closed })
    } else {
      word.lastIndex = at
      const name = word.exec(text)?.[0]
      at += name?.length ?? 1
      if (name) found.push({ kind: 'name', value: name, from, to: at })
      else if (sign.trim()) found.push({ kind: 'other', value: sign, from, to: at })
    }
  }
  return found
}
const isName = (token?: Token) => token?.kind === 'name' && (token.quoted ? token.closed! : !/^\d/.test(token.value))

/** The names before the one that is being written at the end of a text, and where that one begins. */
export function placeAt(text: string) {
  const tokens = tokensOf(text)
  const last = tokens.at(-1)
  const writing = last?.kind === 'name' && last.to === text.length ? last : undefined
  if (writing?.closed) return null
  const from = writing?.from ?? text.length
  const path: string[] = []
  let begin = from
  for (let i = tokens.length - (writing ? 2 : 1); tokens[i]?.value === '.' && tokens[i]!.to === begin; i -= 2) {
    const name = tokens[i - 1]
    // Nothing is below a column.
    if (path.length === 3 || !isName(name) || name!.to !== tokens[i]!.from) return null
    path.unshift(name!.value)
    begin = name!.from
  }
  return { path, word: text.slice(from), from }
}

const notAlias = /^(on|where|group|order|sort|cluster|distribute|join|left|right|inner|outer|full|cross|semi|anti|natural|using|limit|offset|having|qualify|union|minus|set|values|select|as|when|lateral|window|except|intersect|tablesample|pivot|unpivot|version|timestamp|for|with)$/i
/** The tables that a text reads or changes, by their short names and what they are called there. */
export function tablesIn(text: string) {
  const tokens = tokensOf(text)
  const found = new Map<string, string[]>()
  tokens.forEach((token, start) => {
    if (token.quoted || !/^(from|join|into|update|table)$/i.test(token.value)) return
    for (let i = start + 1; ; i++) {
      const full: string[] = []
      for (; isName(tokens[i]); i += 2) {
        full.push(tokens[i]!.value)
        if (tokens[i + 1]?.value !== '.') { i++; break }
      }
      if (full.length !== 3) return
      found.set(full[2]!.toLowerCase(), full)
      if (!tokens[i]?.quoted && tokens[i]?.value.toLowerCase() === 'as') i++
      if (isName(tokens[i]) && (tokens[i]!.quoted || !notAlias.test(tokens[i]!.value))) found.set(tokens[i++]!.value.toLowerCase(), full)
      if (tokens[i]?.value !== ',') return
    }
  })
  return found
}

/** Words that mean something else in SQL without backticks. */
const reserved = new Set(('all and anti any array as asc authorization between both by case cast check collate column constraint create cross current_catalog current_database current_date current_schema current_time current_timestamp current_user '
  + 'date delete desc describe distinct drop else end escape except exists false fetch filter for foreign from full grant group having ilike in inner insert intersect interval into is join lateral leading left like limit localtimestamp map merge minus '
  + 'natural not now null offset on only or order outer overlaps primary qualify references right rlike select semi session_user set some struct table then time timestamp timestamp_ltz timestamp_ntz to trailing true union unique unknown update user using values when where window with within').split(' '))
const escaped = (name: string) => name.replaceAll('`', '``')
const written = (name: string) => (/^[A-Za-z_][A-Za-z0-9_]*$/.test(name) && !reserved.has(name.toLowerCase()) ? name : `\`${escaped(name)}\``)
/** Puts a name in place of the word at the cursor, also if the cursor is in the middle of it. */
function put(view: EditorView, picked: Completion, name: string, from: number, to: number) {
  const { doc } = view.state
  const line = doc.lineAt(to)
  const quoted = doc.sliceString(from, from + 1) === '`'
  // Only the rest of this word, and its backtick. Where a name with spaces ends is a guess,
  // and a wrong one would delete a part of the query, such as its WHERE.
  const rest = quoted ? /^[\p{L}\p{N}_]*`(?!`)/u : /^[\p{L}\p{N}_]*/u
  const { length } = rest.exec(line.text.slice(to - line.from))?.[0] ?? ''
  view.dispatch({ ...insertCompletionText(view.state, quoted ? `\`${escaped(name)}\`` : written(name), from, to + length), annotations: pickedCompletion.of(picked) })
}

type Page = { names?: string[]; next?: string }
async function page(path: string[], page_token?: string): Promise<Page> {
  const [catalog_name, schema_name] = path as [string, string]
  const query = { max_results: 100, page_token }
  const read = (list: { name?: string }[] | undefined) => (list ?? []).flatMap(({ name }) => name ?? [])
  if (!path.length) {
    const { data } = await compatible.GET('/api/2.1/unity-catalog/catalogs', { params: { query } })
    return { names: data && read(data.catalogs), next: data?.next_page_token }
  }
  if (path.length === 1) {
    const { data } = await compatible.GET('/api/2.1/unity-catalog/schemas', { params: { query: { ...query, catalog_name } } })
    return { names: data && read(data.schemas), next: data?.next_page_token }
  }
  if (path.length === 2) {
    const { data } = await compatible.GET('/api/2.1/unity-catalog/tables', { params: { query: { ...query, catalog_name, schema_name, omit_columns: true, omit_properties: true } } })
    return { names: data && read(data.tables), next: data?.next_page_token }
  }
  const { data } = await compatible.GET('/api/2.1/unity-catalog/tables/{full_name}', { params: { path: { full_name: path.join('.') } } })
  return { names: data && read(data.columns) }
}
/** Reads one list, as long as someone still waits for it. */
async function load(path: string[], wanted: () => boolean) {
  const all: string[] = []
  let token: string | undefined
  // Nobody looks through more than this. Writing more letters doesn't load others.
  for (let pages = 0; pages < 20; pages++) {
    const { names, next } = await page(path, token)
    if (!names || !wanted()) throw new Error()
    all.push(...names)
    if (!next || next === token) break
    token = next
  }
  return all
}

/** How long a list is used again. Rights and names can change elsewhere at any time. */
const fresh = 30_000

/** Suggestions for one editor. `forget` drops the lists, because they may be out of date or someone else's. */
export function catalogNames(read: typeof load = load) {
  let lists = new Map<string, { names: Promise<string[]>; until: number }>()
  /** What the last question needs. Loading anything else stops. */
  let needed = new Set<string>()
  /** Whether the editor still waits. Escape ends that without another question. */
  let waiting = () => true
  function list(path: string[]) {
    const key = JSON.stringify(path)
    const known = lists.get(key)
    if (known && known.until > Date.now()) return known.names
    const mine = lists
    const one = { names: read(path, () => mine === lists && needed.has(key) && waiting()), until: Date.now() + fresh }
    lists.set(key, one)
    // Without a catalog there is nothing to suggest. The next letter tries again.
    one.names.catch(() => { if (mine.get(key) === one) mine.delete(key) })
    return one.names
  }
  const kinds = ['namespace', 'namespace', 'class', 'property']
  const source: CompletionSource = async (context) => {
    needed = new Set()
    // A suggestion would replace all of a selection.
    if (!context.state.selection.main.empty) return null
    const text = context.state.doc.toString()
    const place = placeAt(text.slice(0, context.pos))
    if (!place) return null
    const { path, word, from } = place
    if ((!word && !path.length && !context.explicit) || /^\d/.test(word)) return null
    const tables = path.length < 2 ? tablesIn(text) : new Map<string, string[]>()
    const table = path.length === 1 ? tables.get(path[0]!.toLowerCase()) : undefined
    const wanted = table ? [table] : path.length ? [path] : [[], ...new Map([...tables.values()].map((t) => [t.join('.'), t])).values()].slice(0, 6)
    needed = new Set(wanted.map((one) => JSON.stringify(one)))
    const { view } = context
    waiting = () => !view || completionStatus(view.state) !== null
    // The next letter asks again, and finds the same list if it still needs it.
    context.addEventListener('abort', () => {}, { onDocChange: true })
    const mine = lists
    const found = await Promise.all(wanted.map(async (one) => (await list(one).catch(() => [])).map((name) => ({ name, type: kinds[one.length]! }))))
    if (context.aborted || mine !== lists) return null
    const quoted = word.startsWith('`')
    const options = [...new Map(found.flat().reverse().map((one) => [one.name, one])).values()].reverse().map(({ name, type }): Completion => ({
      label: quoted ? `\`${escaped(name)}` : name, displayLabel: name, type, apply: (view, picked, start, end) => put(view, picked, name, start, end),
    }))
    return options.length ? { from, options, validFor: quoted ? /^`[^`]*$/ : /^[\p{L}\p{N}_]*$/u } : null
  }
  return { source: ifNotIn(['String', 'LineComment', 'BlockComment'], source), forget: () => { lists = new Map() } }
}
