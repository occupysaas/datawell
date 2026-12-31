import { compatible, type CompatibleSchemas } from '../api/client'

export interface Rows { columns: string[]; rows: (string | null)[][]; truncated: boolean }
/** Why there are no rows: a message key, or what the server or Spark says. */
export class StatementError extends Error {
  constructor(readonly key: string, readonly said = '') { super(key) }
}
export interface Options {
  warehouse?: string
  /** At most so many rows. */
  limit?: number
  /** At most so many bytes. Without it, a result that is too large fails. */
  bytes?: number
  /** Called while it waits for an environment, and when it runs. */
  onState?: (state: 'PENDING' | 'RUNNING') => void
}

type Answer = CompatibleSchemas['SqlStatementResponse']
interface Refused { response: Response; error?: unknown }
function refusal({ response, error }: Refused) {
  if (response.status === 403) return new StatementError('catalog.noSql')
  const said = (error as { message?: unknown } | undefined)?.message
  return new StatementError('catalog.noAnswer', response.status < 500 && typeof said === 'string' ? said : '')
}

/** The warehouses that this person may use. */
export async function warehouses() {
  const found: { id: string; name: string }[] = []
  let page_token: string | undefined
  do {
    const reply = await compatible.GET('/api/2.0/sql/warehouses', { params: { query: { page_size: 100, page_token } } })
    if (!reply.data) throw refusal(reply)
    for (const one of reply.data.warehouses ?? []) if (one.id) found.push({ id: one.id, name: one.name ?? one.id })
    page_token = reply.data.next_page_token || undefined
  } while (page_token && found.length < 1000)
  if (!found.length) throw new StatementError('catalog.noSql')
  return found
}

/** Waits, or less if `signal` ends. */
const pause = (time: number, signal: AbortSignal) => new Promise<void>((resolve) => {
  const done = () => { clearTimeout(timer); signal.removeEventListener('abort', done); resolve() }
  const timer = setTimeout(done, time)
  signal.addEventListener('abort', done)
})

/** Runs one statement as the person who is signed in. Ending `signal` cancels it. */
export async function runStatement(statement: string, signal: AbortSignal, { warehouse, limit, bytes, onState }: Options = {}): Promise<Rows> {
  const warehouse_id = warehouse ?? (await warehouses())[0]!.id
  signal.throwIfAborted()
  const sent = await compatible.POST('/api/2.0/sql/statements', { body: { statement, warehouse_id, wait_timeout: '0s', row_limit: limit, byte_limit: bytes } })
  if (!sent.data) throw refusal(sent)
  let answer: Answer = sent.data
  const params = { path: { statement_id: answer.statement_id! } }
  let time = 100
  while (answer.status?.state === 'PENDING' || answer.status?.state === 'RUNNING') {
    onState?.(answer.status.state)
    await pause(time, signal)
    if (signal.aborted) {
      await compatible.POST('/api/2.0/sql/statements/{statement_id}/cancel', { params, body: {}, keepalive: true })
      signal.throwIfAborted()
    }
    time = Math.min(1000, time * 2)
    const next = await compatible.GET('/api/2.0/sql/statements/{statement_id}', { params }).catch(() => undefined)
    // One answer that fails to arrive doesn't end the statement.
    if (next?.data) answer = next.data
    else if (next && next.response.status < 500) throw refusal(next)
  }
  if (answer.status?.state !== 'SUCCEEDED') throw new StatementError('catalog.failed', answer.status?.error?.message)
  const rows = [...(answer.result?.data_array ?? [])] as (string | null)[][]
  // A long result comes in parts.
  for (let chunk = answer.result?.next_chunk_index; chunk; ) {
    signal.throwIfAborted()
    const part = await compatible.GET('/api/2.0/sql/statements/{statement_id}/result/chunks/{chunk_index}', { params: { path: { ...params.path, chunk_index: chunk } } })
    if (!part.data) throw refusal(part)
    for (const row of part.data.data_array ?? []) rows.push(row as (string | null)[])
    chunk = part.data.next_chunk_index
  }
  return { columns: (answer.manifest?.schema?.columns ?? []).map((column) => column.name ?? ''), rows, truncated: !!answer.manifest?.truncated }
}
