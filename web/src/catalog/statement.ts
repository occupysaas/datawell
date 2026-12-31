import { compatible, type CompatibleSchemas } from '../api/client'

export interface Rows { columns: string[]; rows: (string | null)[][] }
/** Why there are no rows: a message key, or what Spark says about the statement. */
export class StatementError extends Error {
  constructor(readonly key: string, readonly said = '') { super(key) }
}

type Answer = CompatibleSchemas['SqlStatementResponse']
const refusal = (status: number) => new StatementError(status === 403 ? 'catalog.noSql' : 'catalog.noAnswer')

/** The first warehouse that this person may use. */
async function warehouse() {
  const { data, response } = await compatible.GET('/api/2.0/sql/warehouses', { params: { query: { page_size: 1 } } })
  if (!data) throw refusal(response.status)
  const id = data.warehouses?.[0]?.id
  if (!id) throw new StatementError('catalog.noSql')
  return id
}

/** Runs one statement as the person who is signed in. Ending `signal` cancels it. */
export async function runStatement(statement: string, signal: AbortSignal): Promise<Rows> {
  const sent = await compatible.POST('/api/2.0/sql/statements', { body: { statement, warehouse_id: await warehouse(), wait_timeout: '5s' } })
  if (!sent.data) throw refusal(sent.response.status)
  let answer: Answer = sent.data
  const params = { path: { statement_id: answer.statement_id! } }
  while (answer.status?.state === 'PENDING' || answer.status?.state === 'RUNNING') {
    if (signal.aborted) {
      await compatible.POST('/api/2.0/sql/statements/{statement_id}/cancel', { params, body: {} })
      signal.throwIfAborted()
    }
    await new Promise((resolve) => setTimeout(resolve, 1000))
    const next = await compatible.GET('/api/2.0/sql/statements/{statement_id}', { params })
    // One answer that fails to arrive doesn't end the statement.
    if (next.data) answer = next.data
    else if (next.response.status < 500) throw refusal(next.response.status)
  }
  if (answer.status?.state !== 'SUCCEEDED') throw new StatementError('catalog.failed', answer.status?.error?.message)
  return {
    columns: (answer.manifest?.schema?.columns ?? []).map((column) => column.name ?? ''),
    rows: (answer.result?.data_array ?? []) as (string | null)[][],
  }
}
