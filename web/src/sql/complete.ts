import { ifNotIn, type Completion, type CompletionSource } from '@codemirror/autocomplete'
import { compatible } from '../api/client'

// Names from the catalog while someone writes SQL. The server only lists what this
// person may see, and each list loads when it is needed.
const segment = '(?:`(?:[^`]|``)*`|[\\p{L}_][\\p{L}\\p{N}_]*)'
const before = new RegExp(`((?:${segment}\\.)*)(\`[^\`]*|[\\p{L}\\p{N}_]*)$`, 'u')
const plain = /^[A-Za-z_][A-Za-z0-9_]*$/
const split = (path: string) => [...path.matchAll(new RegExp(segment, 'gu'))].map(([name]) => (name.startsWith('`') ? name.slice(1, -1).replaceAll('``', '`') : name))

/** The names before the one that is being written, and where that one begins. */
export function placeAt(line: string) {
  const [, path = '', word = ''] = before.exec(line)!
  return { path: split(path), word, from: line.length - word.length }
}
/** The tables that a text reads or changes, by their short names and what they are called there. */
export function tablesIn(text: string) {
  const clean = text.replace(/--[^\n]*|\/\*[\s\S]*?\*\/|'(?:[^'\\]|\\.)*'/g, ' ')
  const found = new Map<string, string[]>()
  const notNames = /^(on|where|group|order|join|left|right|inner|outer|full|cross|semi|anti|natural|using|limit|having|union|set|values|select|as|when|lateral|window|except|intersect|tablesample)$/i
  for (const [, path, alias] of clean.matchAll(new RegExp(`\\b(?:from|join|into|update|table)\\s+(${segment}(?:\\.${segment}){2})(?:\\s+(?:as\\s+)?(${segment}))?`, 'giu'))) {
    const full = split(path!)
    found.set(full[2]!.toLowerCase(), full)
    if (alias && !notNames.test(alias)) found.set(split(alias)[0]!.toLowerCase(), full)
  }
  return found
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
async function load(path: string[]) {
  const all: string[] = []
  let token: string | undefined
  // Nobody looks through more than this. Writing more letters doesn't load others.
  for (let pages = 0; pages < 20; pages++) {
    const { names, next } = await page(path, token)
    if (!names) throw new Error()
    all.push(...names)
    if (!next || next === token) break
    token = next
  }
  return all
}

/** Suggestions for one editor. `forget` drops the lists, because running SQL can change them. */
export function catalogNames(read: (path: string[]) => Promise<string[]> = load) {
  const lists = new Map<string, Promise<string[]>>()
  function list(path: string[]) {
    const key = JSON.stringify(path)
    const known = lists.get(key)
    if (known) return known
    const loading = read(path)
    lists.set(key, loading)
    // Without a catalog there is nothing to suggest. The next letter tries again.
    loading.catch(() => { if (lists.get(key) === loading) lists.delete(key) })
    return loading
  }
  const kinds = ['namespace', 'namespace', 'class', 'property']
  async function options(path: string[]): Promise<Completion[]> {
    const names = await list(path).catch(() => [])
    return names.map((label) => ({ label, type: kinds[path.length], apply: plain.test(label) ? label : `\`${label.replaceAll('`', '``')}\`` }))
  }
  const source: CompletionSource = async (context) => {
    const line = context.state.doc.lineAt(context.pos)
    const { path, word, from } = placeAt(line.text.slice(0, context.pos - line.from))
    if ((!word && !path.length && !context.explicit) || path.length > 3 || /^\d/.test(word)) return null
    const tables = tablesIn(context.state.doc.toString())
    const table = path.length === 1 ? tables.get(path[0]!.toLowerCase()) : undefined
    const wanted = table ? [table] : path.length ? [path] : [[], ...new Map([...tables.values()].map((t) => [t.join('.'), t])).values()].slice(0, 6)
    const found = (await Promise.all(wanted.map(options))).flat()
    if (context.aborted || !found.length) return null
    const seen = new Set<string>()
    const quoted = word.startsWith('`')
    return {
      from: line.from + from,
      // A backtick that is there already belongs to the name.
      options: found.filter(({ label }) => !seen.has(label) && seen.add(label)).map((one) => (quoted ? { ...one, displayLabel: one.label, label: `\`${one.label}`, apply: `\`${one.label.replaceAll('`', '``')}\`` } : one)),
      validFor: quoted ? /^`[^`]*$/ : /^[\p{L}\p{N}_]*$/u,
    }
  }
  return { source: ifNotIn(['String', 'LineComment', 'BlockComment'], source), forget: () => lists.clear() }
}
