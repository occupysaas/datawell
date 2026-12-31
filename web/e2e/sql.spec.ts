import { expect, test, type Page } from '@playwright/test'
import { checkPage, open } from './helpers'

// There is no Spark in this test, so it answers for DataWell.
interface Sent { statement: string; warehouse_id: string; row_limit: number }
const api = '**/api/2.0/sql/'
async function pretend(page: Page, warehouses = [{ id: 'w1', name: 'SQL' }]) {
  const [sent, cancelled]: [Sent[], string[]] = [[], []]
  await page.route(api + 'warehouses?*', (route) => route.fulfill({ json: { warehouses } }))
  await page.route(api + 'statements', (route) => {
    sent.push(route.request().postDataJSON() as Sent)
    return route.fulfill({ json: { statement_id: String(sent.length), status: { state: 'PENDING' } } })
  })
  const asked: Record<string, number> = {}
  await page.route(api + 'statements/*', (route) => {
    const statement_id = route.request().url().split('/').pop()!
    const { statement } = sent[Number(statement_id) - 1]!
    const reply = (state: string, more = {}) => route.fulfill({ json: { statement_id, status: { state }, ...more } })
    const table = (names: string[], data_array: (string | null)[][], more = {}, truncated = false) =>
      reply('SUCCEEDED', { manifest: { truncated, schema: { columns: names.map((name) => ({ name })) } }, result: { data_array, ...more } })
    asked[statement_id] = (asked[statement_id] ?? 0) + 1
    if (statement.includes('forever') || asked[statement_id] === 1) return reply('RUNNING')
    if (statement.includes('wrong')) return route.fulfill({ json: { statement_id, status: { state: 'FAILED', error: { message: '[NO] <b>wrong</b>' } } } })
    if (statement.includes('CREATE')) return table([], [])
    return table(['n', 'text'], Array.from({ length: 150 }, (_, i) => [String(i), i ? '<i>x</i>' : null]), { next_chunk_index: 1 }, true)
  })
  await page.route(api + 'statements/*/result/chunks/1', (route) => route.fulfill({ json: { data_array: [['last', 'part']] } }))
  await page.route(api + 'statements/*/cancel', (route) => {
    cancelled.push(route.request().url().split('/').at(-2)!)
    return route.fulfill({ json: {} })
  })
  return { sent, cancelled }
}
async function write(page: Page, text: string) {
  await page.getByRole('textbox', { name: 'Query' }).click()
  await page.keyboard.press('ControlOrMeta+a')
  // Typed over colored text, Chrome tries to keep the color with an inline style. The
  // server's policy refuses that, which changes nothing but would be reported below.
  await page.keyboard.press('Delete')
  await page.keyboard.type(text)
}

test('someone writes a query and reads the result', async ({ page }) => {
  const refused: string[] = []
  page.on('console', (message) => { if (/Content.Security.Policy/i.test(message.text())) refused.push(message.text()) })
  const { sent } = await pretend(page)
  await open(page, '/sql')
  await expect(page.getByRole('button', { name: 'Run' })).toBeDisabled()
  await checkPage(page)
  await write(page, 'SELECT * FROM many')
  await page.keyboard.press('ControlOrMeta+Enter')
  await expect(page.getByText('The first 151 rows. There are more.')).toBeVisible()
  await expect(page.getByRole('cell', { name: '<i>x</i>' }).first()).toBeVisible()
  await expect(page.getByRole('cell', { name: 'NULL' })).toBeVisible()
  await checkPage(page)
  await page.getByRole('button', { name: 'Next' }).click()
  await expect(page.getByRole('cell', { name: 'last' })).toBeVisible()
  expect(sent).toEqual([{ statement: 'SELECT * FROM many', warehouse_id: 'w1', row_limit: 1000, wait_timeout: '0s' }])

  await write(page, 'CREATE TABLE a')
  await page.getByRole('button', { name: 'Run' }).click()
  await expect(page.getByRole('status').filter({ hasText: 'Done' })).toBeVisible()
  await write(page, 'wrong')
  await page.getByRole('button', { name: 'Run' }).click()
  await expect(page.getByText('[NO] <b>wrong</b>')).toBeVisible()
  await checkPage(page)
  // The text is still there after a reload.
  await page.reload()
  await expect(page.getByRole('textbox', { name: 'Query' })).toHaveText('wrong')
  expect(refused).toEqual([])
})

test('a query is stopped, by a button and by leaving', async ({ page }) => {
  const { sent, cancelled } = await pretend(page, [{ id: 'w1', name: 'SQL' }, { id: 'w2', name: 'Large' }])
  await open(page, '/sql')
  await page.getByLabel('SQL warehouse').selectOption('Large')
  await write(page, 'forever')
  await page.getByRole('button', { name: 'Run' }).click()
  await expect(page.getByText('Running…')).toBeVisible()
  await page.getByRole('button', { name: 'Stop' }).click()
  await expect(page.getByText('Stopped')).toBeVisible()
  expect(cancelled).toEqual(['1'])
  await checkPage(page)
  await page.getByRole('button', { name: 'Run' }).click()
  await expect(page.getByText('Running…')).toBeVisible()
  await page.getByRole('link', { name: 'Catalog' }).click()
  await expect.poll(() => cancelled).toEqual(['1', '2'])
  expect(sent.map((one) => one.warehouse_id)).toEqual(['w2', 'w2'])
})

test('the page works on a phone, in Hebrew and in the dark', async ({ page }) => {
  await pretend(page)
  await page.addInitScript(() => { for (let i = 0; i < 200; i++) sessionStorage.setItem(`datawell.sql.${i}`, 'SELECT 1') })
  await page.setViewportSize({ width: 360, height: 740 })
  await open(page, '/sql', 'he', 'dark')
  await page.getByRole('button', { name: 'הרצה' }).click()
  await expect(page.getByRole('cell', { name: 'NULL' })).toBeVisible()
  await checkPage(page)
})

test('without the runner, the page says so', async ({ page }) => {
  await open(page, '/sql')
  await write(page, 'SELECT 1')
  await page.getByRole('button', { name: 'Run' }).click()
  await expect(page.getByText('Running code isn\'t set up on this server.')).toBeVisible()
  await checkPage(page)
})
