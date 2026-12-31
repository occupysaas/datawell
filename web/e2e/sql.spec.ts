import { readFile } from 'node:fs/promises'
import { expect, test, type Page } from '@playwright/test'
import { checkPage, open } from './helpers'

// There is no Spark in this test, so it answers for DataWell.
interface Sent { statement: string; warehouse_id: string; row_limit: number; byte_limit?: number }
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
    if (statement.includes('days')) return table(['day', 'bikes', 'lent', 'shop'], [['2026-01-01', '12', '-3', 'Kyoto'], ['2026-01-02', null, '4', 'Lyon'], ['2026-01-05', '31', '9', 'Porto']])
    if (statement.includes('few')) return table(['n', 'a,b'], [['-1', '=1+1'], [null, 'שלום "x"']])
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

test('the editor suggests names that this person may see', async ({ page }) => {
  await pretend(page)
  const refused: string[] = []
  page.on('console', (message) => { if (/Content.Security.Policy/i.test(message.text())) refused.push(message.text()) })
  const names = '**/api/2.1/unity-catalog/'
  await page.route(names + 'catalogs?*', (route) => route.fulfill({ json: { catalogs: [{ name: 'main' }, { name: 'my data' }] } }))
  await page.route(names + 'schemas?*', (route) => route.fulfill({ json: { schemas: [{ name: 'shop' }] } }))
  await page.route(names + 'tables?*', (route) => route.fulfill({ json: { tables: [{ name: 'bikes' }, { name: '<b>x</b>' }] } }))
  await page.route(names + 'tables/main.shop.bikes', (route) => route.fulfill({ json: { columns: [{ name: 'frame_size' }] } }))
  await open(page, '/sql', 'en', 'dark')
  const [editor, list] = [page.getByRole('textbox', { name: 'Query' }), page.getByRole('listbox')]
  const pick = async (name: string) => {
    await expect(list.getByRole('option', { name, exact: true })).toHaveAttribute('aria-selected', 'true')
    await page.waitForTimeout(100) // It ignores keys that were meant for the text just before it opened.
    await page.keyboard.press('Enter')
    await expect(list).toHaveCount(0)
  }
  await write(page, 'SELECT * FROM mai')
  await pick('main')
  await page.keyboard.type('.')
  await pick('shop')
  await page.keyboard.type('.')
  await expect(list.getByRole('option', { name: '<b>x</b>' })).toBeVisible()
  await checkPage(page)
  await page.keyboard.type('bi')
  await pick('bikes')
  await page.keyboard.type(' WHERE fra')
  await pick('frame_size')
  await expect(editor).toHaveText('SELECT * FROM main.shop.bikes WHERE frame_size')
  // Names are asked for again after someone was in another tab.
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  const again = page.waitForRequest(/tables\/main\.shop\.bikes/)
  await page.keyboard.type(' AND fra')
  await again
  await pick('frame_size')
  await write(page, 'SELECT * FROM main.shop.bikes WHERE frame_size')
  await page.keyboard.press('Escape')
  // Without a list, Enter begins a new line. Tab leaves the editor, with a list or without.
  await page.keyboard.press('Enter')
  await page.keyboard.type('gro')
  await expect(list).toBeVisible()
  await page.keyboard.press('Tab')
  await expect(page.getByRole('button', { name: 'Run' })).toBeFocused()
  await expect(editor).toHaveText('SELECT * FROM main.shop.bikes WHERE frame_sizegro')
  expect(refused).toEqual([])
})

test('Escape ends the search for names', async ({ page }) => {
  await pretend(page)
  let asked = 0
  let go = () => {}
  const wait = new Promise<void>((resolve) => (go = resolve))
  await page.route('**/api/2.1/unity-catalog/catalogs?*', async (route) => {
    asked++
    await wait
    await route.fulfill({ json: { catalogs: [{ name: `c${asked}` }], next_page_token: `${asked}` } })
  })
  await open(page, '/sql')
  const [first, answered] = [page.waitForRequest(/unity-catalog\/catalogs/), page.waitForResponse(/unity-catalog\/catalogs/)]
  await write(page, 'zz')
  await first
  await page.keyboard.press('Escape')
  go()
  await answered
  await page.waitForTimeout(300)
  expect(asked).toBe(1)
})

test('without the runner, the page says so', async ({ page }) => {
  await open(page, '/sql')
  await write(page, 'SELECT 1')
  await page.getByRole('button', { name: 'Run' }).click()
  await expect(page.getByText('Running code isn\'t set up on this server.')).toBeVisible()
  await checkPage(page)
})

test('a result is downloaded as a file', async ({ page }) => {
  const { sent } = await pretend(page)
  const refused: string[] = []
  page.on('console', (message) => { if (/Content.Security.Policy/i.test(message.text())) refused.push(message.text()) })
  await open(page, '/sql')
  await write(page, 'few')
  await page.getByRole('button', { name: 'Run' }).click()
  const dialog = page.getByRole('dialog', { name: 'Download as CSV' })
  const save = async () => {
    const [file] = await Promise.all([page.waitForEvent('download'), dialog.getByRole('button', { name: 'Download' }).click()])
    return { name: file.suggestedFilename(), text: await readFile(await file.path(), 'utf8') }
  }
  await page.getByRole('button', { name: 'Download as CSV' }).click()
  await expect(dialog.getByText('Rows in the file: 2')).toBeVisible()
  await checkPage(page)
  expect(await save()).toEqual({ name: 'result.csv', text: 'n,"a,b"\r\n-1,\'=1+1\r\n,"שלום ""x"""\r\n' })
  await expect(dialog.getByText('Done. Rows in the file: 2')).toBeVisible()
  expect(sent).toHaveLength(1) // The page had all of it, so nothing ran again.
  await dialog.getByRole('button', { name: 'Close' }).first().click()

  // Too much for the page. What ran is what is downloaded, not what was typed since.
  await write(page, 'SELECT * FROM many')
  await page.getByRole('button', { name: 'Run' }).click()
  await expect(page.getByText('There are more.')).toBeVisible()
  await write(page, 'something else')
  await page.getByRole('button', { name: 'Download as CSV' }).click()
  await expect(dialog.getByText('the query runs again')).toBeVisible()
  await checkPage(page)
  const { text } = await save()
  expect(text.split('\r\n')).toHaveLength(153)
  await expect(dialog.getByText('The file has the first 151 rows. There are more.')).toBeVisible()
  expect(sent.at(-1)).toMatchObject({ statement: 'SELECT * FROM many', row_limit: 100_000, byte_limit: 26_214_400 })
  expect(refused).toEqual([])
})

test('a result is drawn, and the chart is saved with the query', async ({ page }) => {
  // Saving checks the warehouse, so this one is real.
  const { warehouses } = await (await page.request.get('/api/2.0/sql/warehouses')).json() as { warehouses: { id: string; name: string }[] }
  await pretend(page, warehouses)
  const refused: string[] = []
  page.on('console', (message) => { if (/Content.Security.Policy/i.test(message.text())) refused.push(message.text()) })
  await open(page, '/sql')
  await write(page, 'days')
  await page.getByRole('button', { name: 'Run' }).click()
  await page.getByRole('tab', { name: 'Chart' }).click()
  const chart = page.getByRole('group', { name: 'Chart' })
  const marks = chart.locator('[data-mark]')
  // Dates become a line, with a gap where a value is missing.
  await expect(page.getByLabel('Kind of chart')).toHaveValue('line')
  await expect(marks).toHaveCount(2)
  await page.getByLabel('Kind of chart').selectOption('Bars')
  await expect(marks).toHaveCount(2)
  await page.getByLabel('Values 2').selectOption('lent')
  await expect(marks).toHaveCount(5)
  await checkPage(page)
  await chart.focus()
  await page.keyboard.press('End')
  await expect(page.getByRole('status').filter({ hasText: '2026-01-05' })).toContainText(/bikes 31\s*lent 9/)
  await page.keyboard.press('ArrowLeft')
  await expect(page.getByRole('status').filter({ hasText: '2026-01-02' })).toContainText(/bikes NULL\s*lent 4/)
  await chart.locator('svg').hover({ position: { x: 90, y: 100 } })
  await expect(page.getByRole('status').filter({ hasText: '2026-01-01' })).toBeVisible()

  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await page.getByRole('dialog').getByLabel('Name').fill(`Chart ${Date.now()}`)
  await page.getByRole('dialog').getByRole('button', { name: 'Save' }).click()
  await expect(page).toHaveURL(/\/sql\/./)
  await expect(marks).toHaveCount(5) // The result stays.
  await page.reload()
  await page.getByRole('button', { name: 'Run' }).click()
  await expect(marks).toHaveCount(5)
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeDisabled()
  await page.getByLabel('Values 1').selectOption('None')
  await expect(marks).toHaveCount(3)
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  expect(refused).toEqual([])

  await write(page, 'many')
  await page.getByRole('button', { name: 'Run' }).click()
  await page.getByRole('button', { name: 'Stop' }).waitFor({ state: 'detached' })
  await expect(page.getByText('There are no numbers to draw')).toBeVisible()
  await checkPage(page)
})

test('a late answer never shows up under another query', async ({ page }) => {
  await pretend(page)
  const made = await page.request.post('/api/2.0/sql/queries', { data: { query: { display_name: 'Other', query_text: 'other' } } })
  const { id } = await made.json() as { id: string }
  await open(page, `/sql/${id}`)
  await page.getByRole('button', { name: 'New query' }).click()
  await write(page, 'many')
  let go = () => {}
  const wait = new Promise<void>((resolve) => (go = resolve))
  const last = page.waitForRequest(/chunks\/1/)
  await page.route('**/chunks/1', async (route) => { await wait; await route.fulfill({ json: { data_array: [['last', 'part']] } }) })
  await page.getByRole('button', { name: 'Run' }).click()
  await last
  await page.goBack()
  await expect(page.getByRole('heading', { level: 1, name: 'Other' })).toBeVisible()
  const answered = page.waitForResponse(/chunks\/1/)
  go()
  await answered
  await expect(page.getByRole('button', { name: 'Run' })).toBeEnabled()
  await expect(page.getByRole('table')).toHaveCount(0)
  await expect(page.getByText('Stopped')).toHaveCount(0)
})
