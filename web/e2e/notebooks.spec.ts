import { expect, test } from '@playwright/test'
import { checkPage, open } from './helpers'

const unique = () => Math.random().toString(36).slice(2, 8)

test('a notebook is made, changed, renamed and deleted', async ({ page }) => {
  // What the server's Content-Security-Policy refuses is reported here.
  const refused: string[] = []
  page.on('console', (message) => { if (/Content.Security.Policy/i.test(message.text())) refused.push(message.text()) })
  const folder = `Sales ${unique()}`
  await open(page, '/notebooks?path=/Shared')
  await page.getByRole('button', { name: 'New folder' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('Name').fill('a/b')
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(dialog.getByText('without a slash')).toBeVisible()
  await dialog.getByLabel('Name').fill(folder)
  await dialog.getByRole('button', { name: 'Save' }).click()
  await page.getByRole('link', { name: folder }).click()
  await expect(page.getByText('This folder is empty')).toBeVisible()

  await page.getByRole('button', { name: 'New notebook' }).click()
  await dialog.getByLabel('Name').fill('Weekly report')
  await dialog.getByRole('button', { name: 'Save' }).click()
  const notebook = page.getByRole('dialog', { name: 'Weekly report' })
  await notebook.getByRole('button', { name: 'Add code' }).click()
  const code = notebook.getByRole('textbox').last()
  await code.click()
  await page.keyboard.type('total = 1 + 2')
  await notebook.getByRole('button', { name: 'Add text' }).click()
  await notebook.getByRole('textbox').last().click()
  await page.keyboard.type('# Result <img src=x>')
  await notebook.getByRole('button', { name: 'Edit' }).click()
  await expect(notebook.getByRole('heading', { name: 'Result <img src=x>' })).toBeVisible()
  await checkPage(page)

  // Leaving asks first, also with the browser's own button.
  await page.goBack()
  await page.getByRole('dialog', { name: 'Discard your changes?' }).getByRole('button', { name: 'Keep editing' }).click()
  await notebook.getByRole('button', { name: 'Save' }).click()
  await expect(notebook.getByRole('status').filter({ hasText: 'Saved' })).toBeVisible()
  await page.reload()
  await expect(notebook.getByRole('heading', { name: 'Result <img src=x>' })).toBeVisible()
  await expect(notebook.getByText('total = 1 + 2')).toBeVisible()

  // Someone else saves meanwhile, so this save must not replace theirs.
  const path = `/Shared/${folder}/Weekly report`
  expect((await page.request.post('/api/2.0/workspace/import', { data: { path, format: 'SOURCE', language: 'PYTHON', overwrite: true, content: Buffer.from('theirs = 1').toString('base64') } })).ok()).toBe(true)
  await notebook.getByRole('button', { name: 'Add code' }).click()
  await notebook.getByRole('button', { name: 'Save' }).click()
  await expect(notebook.getByText('Someone else saved this notebook meanwhile.')).toBeVisible()
  const stored = await (await page.request.get(`/api/2.0/workspace/export?path=${encodeURIComponent(path)}`)).json()
  expect(Buffer.from(stored.content, 'base64').toString()).toContain('theirs = 1')
  await notebook.getByRole('button', { name: 'Close' }).click()
  await notebook.getByRole('button', { name: 'Discard' }).click()

  await page.getByRole('button', { name: 'Actions for Weekly report' }).click()
  await page.getByRole('menuitem', { name: 'Rename' }).click()
  await dialog.getByLabel('Name').fill('Monthly report')
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('link', { name: 'Monthly report' })).toBeVisible()
  await checkPage(page)
  await page.getByRole('navigation', { name: 'Folder' }).getByRole('link', { name: 'Shared' }).click()
  await page.getByRole('button', { name: `Actions for ${folder}` }).click()
  await page.getByRole('menuitem', { name: 'Delete' }).click()
  await dialog.getByRole('button', { name: 'Delete' }).click()
  await expect(page.getByRole('link', { name: folder })).toHaveCount(0)
  expect(refused).toEqual([])
})

test('going elsewhere loses nothing, and changes nothing by mistake', async ({ page }) => {
  const id = unique()
  await open(page, '/')
  const post = async (path: string, data: object) => expect((await page.request.post(`/api/2.0/workspace/${path}`, { data })).ok()).toBe(true)
  const make = (path: string) => post('import', { path, format: 'SOURCE', language: 'PYTHON', content: Buffer.from('x = 1').toString('base64') })
  const folder = `/Shared/Going ${id}`
  await post('mkdirs', { path: `${folder}/inside` })
  await make(`${folder}/first`)
  await make(`${folder}/second`)

  // Straight from one open notebook to another one.
  await open(page, `/notebooks?path=${encodeURIComponent(folder)}`)
  await page.getByRole('link', { name: 'first' }).click()
  await page.getByRole('dialog', { name: 'first' }).getByRole('button', { name: 'Close' }).click()
  await page.getByRole('link', { name: 'second' }).click()
  const second = page.getByRole('dialog', { name: 'second' })
  await second.getByRole('button', { name: 'Add code' }).click()
  // The editor stays while its cell becomes text.
  await second.getByRole('textbox').last().click()
  await page.keyboard.type('%md written on')
  await expect(second.getByRole('textbox').last()).toContainText('%md written on')
  await page.evaluate(() => history.go(-2))
  await page.getByRole('dialog', { name: 'Discard your changes?' }).getByRole('button', { name: 'Keep editing' }).click()
  await expect(second.getByRole('textbox').last()).toContainText('%md written on')
  await second.getByRole('button', { name: 'Close' }).click()
  await second.getByRole('button', { name: 'Discard' }).click()

  // Someone replaces a folder while its question is open.
  await page.getByRole('button', { name: 'Actions for inside' }).click()
  await page.getByRole('menuitem', { name: 'Delete' }).click()
  await post('delete', { path: `${folder}/inside`, recursive: true })
  await post('mkdirs', { path: `${folder}/inside/theirs` })
  await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect((await page.request.get(`/api/2.0/workspace/get-status?path=${encodeURIComponent(folder)}/inside/theirs`)).ok()).toBe(true)

  // A slow answer doesn't close the next dialog.
  let go = () => {}
  const wait = new Promise<void>((resolve) => (go = resolve))
  await page.route('**/workspace/mkdirs', async (route) => { await wait; await route.continue() })
  await page.getByRole('button', { name: 'New folder' }).click()
  await page.getByRole('dialog').getByLabel('Name').fill('slow')
  await page.getByRole('dialog').getByRole('button', { name: 'Save' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Discard' }).click()
  await page.getByRole('button', { name: 'New notebook' }).click()
  await page.getByRole('dialog').getByLabel('Name').fill('mine')
  go()
  await expect(page.getByRole('link', { name: 'slow', includeHidden: true })).toHaveCount(1)
  await expect(page.getByRole('dialog').getByLabel('Name')).toHaveValue('mine')
})

test('someone who may only read sees no way to change a notebook', async ({ page, browser, baseURL }) => {
  const id = unique()
  await open(page, '/')
  const email = `reader-${id}@example.com`
  const made = await page.request.post('/datawell/1/people', { data: { name: 'Mei Tanaka', email } })
  const { token } = await made.json()
  const path = `/Shared/Read ${id}`
  // Nothing of this may be asked for, whatever the browser does while it reads it.
  const nasty = '<script src="/x?a"></script><link rel=stylesheet href="/x?b"><link rel=preload as=image href="/x?c"><b>bold</b><img src="/x?d" srcset="/x?e 2x" onerror="document.title=1"><picture><source srcset="/x?f"><img src="/x?g"></picture><iframe src="/x?h"></iframe><video src="/x?i" poster="/x?j"></video><svg><image href="/x?k"/></svg><object data="/x?l"></object><embed src="/x?m"><input type=image src="/x?n"><table background="/x?o"><tr><td style="background:url(/x?p)">cell</td></tr></table>'
  const cells = [{ cell_type: 'code', id: 'a', metadata: {}, execution_count: 1, source: '%sql\nSELECT 1', outputs: [{ output_type: 'display_data', metadata: {}, data: { 'text/html': nasty } }, { output_type: 'stream', name: 'stdout', text: 'plain' }] }]
  const content = Buffer.from(JSON.stringify({ nbformat: 4, nbformat_minor: 5, metadata: {}, cells })).toString('base64')
  expect((await page.request.post('/api/2.0/workspace/import', { data: { path, format: 'JUPYTER', language: 'PYTHON', content } })).ok()).toBe(true)

  const context = await browser.newContext({ baseURL, storageState: { cookies: [], origins: [] } })
  const reader = await context.newPage()
  await open(reader, `/password#${token}`)
  for (const field of await reader.locator('input[type=password]').all()) await field.fill('correct horse battery')
  await reader.locator('form button[type=submit]').click()
  await expect(reader).not.toHaveURL(/password/)
  if (/sign-in/.test(reader.url())) {
    await reader.getByLabel('Email address').fill(email)
    await reader.getByLabel('Password').fill('correct horse battery')
    await reader.getByRole('button', { name: 'Sign in' }).click()
    await expect(reader).not.toHaveURL(/sign-in/)
  }
  const loaded: string[] = []
  reader.on('request', (request) => { if (new URL(request.url()).pathname === '/x') loaded.push(request.url()) })
  await open(reader, `/notebooks/open?path=${encodeURIComponent(path)}`)
  const notebook = reader.getByRole('dialog', { name: `Read ${id}` })
  await expect(notebook.getByText('You can read this notebook, but not change it.')).toBeVisible()
  await expect(notebook.locator('b', { hasText: 'bold' })).toBeVisible()
  await expect(notebook.getByText('Left out, because it isn’t safe to show')).toContainText('script')
  await expect(notebook.getByText('plain', { exact: true })).toBeVisible()
  await expect(notebook.getByRole('button')).toHaveCount(1) // the X
  await notebook.getByRole('textbox').click()
  await reader.keyboard.type('x')
  await expect(notebook.getByRole('textbox')).not.toContainText('x')
  await checkPage(reader)
  await reader.waitForLoadState('networkidle')
  expect(loaded).toEqual([])
  await reader.evaluate(() => fetch('/x?watched')) // or the line above would prove nothing
  await expect.poll(() => loaded.length).toBe(1)
  await context.close()
})

// The server of these tests can't run code, so this answers in its place. The whole way,
// with Spark, is in scripts/check-preview.sh.
test('cells run, show what came out, and can be stopped', async ({ page }) => {
  const refused: string[] = []
  page.on('console', (message) => { if (/Content.Security.Policy/i.test(message.text())) refused.push(message.text()) })
  const path = `/Shared/Run ${unique()}`
  const cells = ['print(1)', '# Words', '%sql SELECT 1', 'while True: pass'].map((source, i) => ({ cell_type: i === 1 ? 'markdown' : 'code', id: i === 3 ? 'constructor' : `c${i}`, metadata: {}, source, ...(i !== 1 && { execution_count: 1, outputs: i ? [] : [{ output_type: 'stream', name: 'stdout', text: 'from the file' }] }) }))
  await open(page, '/')
  const email = (await (await page.request.get('/datawell/1/session')).json()).user.emailAddress
  expect((await page.request.post('/api/2.0/workspace/import', { data: { path, format: 'JUPYTER', language: 'PYTHON', content: Buffer.from(JSON.stringify({ nbformat: 4, nbformat_minor: 5, metadata: {}, cells })).toString('base64') } })).ok()).toBe(true)

  type Run = { run_id: number; cell: string; text: string; state: string; outputs: object[] }
  const runs: Run[] = []
  const made: string[] = []
  let cluster = ''
  let restarts = 0
  let slow: Promise<void> | undefined
  const picture = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=='
  const shows: Record<string, { state: string; outputs: object[] }> = {
    c0: { state: 'SUCCEEDED', outputs: [{ kind: 'text', text: '\u001b[31m<b>one</b>\u001b[0m\n' }, { kind: 'picture', type: 'image/png', data: picture }, { kind: 'packages', packages: [{ name: 'six', version: '1.17.0', licence: 'MIT', kind: 'open' }], restart: true }] },
    c2: { state: 'SUCCEEDED', outputs: [{ kind: 'table', columns: [{ name: 'n', type: 'int' }], rows: Array.from({ length: 150 }, (_, i) => [i ? String(i) : null]), more: true }] },
    constructor: { state: 'RUNNING', outputs: [{ kind: 'text', text: 'begun' }] },
  }
  await page.route('**/api/2.1/clusters/*', async (route) => {
    const what = new URL(route.request().url()).pathname.split('/').pop()!
    made.push(what)
    if (what === 'spark-versions') return route.fulfill({ json: { versions: [{ key: '4', name: '4' }] } })
    if (what === 'create') {
      cluster = 'PENDING'
      return route.fulfill({ json: { cluster_id: 'mine' } })
    }
    const now = cluster
    if (cluster) cluster = 'RUNNING'
    return route.fulfill({ json: { clusters: [{ cluster_id: 'theirs', cluster_name: 'Theirs', state: 'RUNNING', single_user_name: 'ben@example.com' }, ...(now ? [{ cluster_id: 'mine', cluster_name: 'Notebooks', state: now, single_user_name: email }] : [])] } })
  })
  await page.route('**/datawell/1/notebooks/**', async (route) => {
    const url = new URL(route.request().url())
    if (url.pathname.endsWith('/interrupt')) {
      for (const run of runs) if (run.state === 'RUNNING') run.state = 'INTERRUPTED'
      return route.fulfill({ status: 204 })
    }
    if (url.pathname.endsWith('/restart')) {
      restarts++
      return route.fulfill({ status: 204 })
    }
    if (url.pathname.endsWith('/outputs')) {
      const run = runs.find((one) => one.run_id === Number(url.pathname.split('/').at(-2)))!
      const outputs = run.outputs.slice(Number(url.searchParams.get('from') ?? 0))
      return route.fulfill({ json: { state: run.state, outputs, next: run.outputs.length } })
    }
    if (route.request().method() === 'POST') {
      const body = route.request().postDataJSON() as { cluster_id: string; cells: { cell: string; text: string }[] }
      expect(body.cluster_id).toBe('mine')
      const added = body.cells.map(({ cell, text }, i) => ({ run_id: runs.length + i + 1, cell, text, ...structuredClone(shows[cell]!) }))
      runs.push(...added)
      await slow
      return route.fulfill({ json: { runs: added.map((one) => one.run_id) } })
    }
    const latest = new Map(runs.map((run) => [run.cell, run]))
    return route.fulfill({ json: {
      may_run: true,
      sessions: runs.length ? [{ session_id: 's', cluster_id: 'mine', created_at: new Date().toISOString(), packages: [], needs_restart: false }] : [],
      runs: [...latest.values()].map((run) => ({ ...run, session_id: 's', language: 'PYTHON', cleared: false, outputs: run.outputs.length })),
    } })
  })

  await open(page, `/notebooks/open?path=${encodeURIComponent(path)}`)
  const notebook = page.getByRole('dialog', { name: path.slice(8) })
  await expect(notebook.getByText('from the file')).toBeVisible()
  await notebook.getByRole('button', { name: 'Run all' }).click()
  const first = notebook.getByRole('group', { name: 'Output of cell 1' })
  await expect(first.getByText('<b>one</b>')).toBeVisible() // as text, without its colour
  await expect(notebook.getByText('from the file')).toHaveCount(0)
  await expect(first.getByRole('img')).toHaveJSProperty('width', 1)
  await expect(first.getByRole('cell', { name: '1.17.0' })).toBeVisible()
  const table = notebook.getByRole('group', { name: 'Output of cell 3' })
  await expect(table.getByText('There are more.')).toBeVisible()
  await expect(table.getByRole('row')).toHaveCount(101)
  await expect(notebook.getByRole('group', { name: 'Output of cell 4' }).getByText('begun')).toBeVisible()
  expect(made.filter((what) => what === 'create')).toHaveLength(1)
  expect(runs.map((run) => run.cell)).toEqual(['c0', 'c2', 'constructor']) // no text

  await notebook.getByRole('button', { name: 'Stop' }).click()
  await expect(notebook.getByRole('group', { name: 'Output of cell 4' }).getByText('Stopped')).toBeVisible()
  await notebook.getByRole('button', { name: 'Restart Python' }).click()
  await expect.poll(() => restarts).toBe(1)
  await checkPage(page)

  // With results, only after a question, and only what belongs to the present text.
  const stored = async () => JSON.parse(Buffer.from((await (await page.request.get(`/api/2.0/workspace/export?format=JUPYTER&path=${encodeURIComponent(path)}`)).json()).content, 'base64').toString())
  await expect(notebook.getByRole('button', { name: 'Save', exact: true })).toBeDisabled()
  await notebook.getByRole('button', { name: 'Save with results' }).click()
  const question = page.getByRole('dialog', { name: 'Save with results' })
  await expect(question.getByText('Everyone who can read this notebook')).toBeVisible()
  await checkPage(page)
  await question.getByRole('button', { name: 'Save' }).click()
  await expect(notebook.getByRole('status').filter({ hasText: 'Saved' })).toBeVisible()
  const file = await stored()
  expect(file.cells[2].outputs[0].data['text/html']).toContain('<td><i>NULL</i></td>')
  expect(file.cells[0].outputs).toHaveLength(3)

  // The key runs a cell too. What was shown belongs to the text from before.
  await notebook.getByRole('textbox').first().click()
  await page.keyboard.press('Control+End')
  await page.keyboard.type(' # new')
  await expect(first.getByText('the cell was changed since')).toBeVisible()
  await page.keyboard.press('Control+Enter')
  await expect(first.getByText('the cell was changed since')).toHaveCount(0)
  expect(runs.at(-1)).toMatchObject({ cell: 'c0', text: 'print(1) # new' })

  // Stopping also reaches a cell that is still on its way to the server.
  let arrive = () => {}
  slow = new Promise<void>((resolve) => (arrive = resolve))
  const before = runs.length
  await notebook.getByRole('button', { name: 'Run: Cell 4' }).click()
  await expect.poll(() => runs.length).toBe(before + 1)
  await notebook.getByRole('button', { name: 'Stop' }).click()
  expect(runs.at(-1)!.state).toBe('RUNNING')
  arrive()
  await expect.poll(() => runs.at(-1)!.state).toBe('INTERRUPTED')
  await expect(notebook.getByRole('group', { name: 'Output of cell 4' }).getByText('Stopped')).toBeVisible()

  // So does closing the notebook after that.
  slow = new Promise<void>((resolve) => (arrive = resolve))
  await notebook.getByRole('button', { name: 'Run: Cell 4' }).click()
  await expect.poll(() => runs.length).toBe(before + 2)
  await notebook.getByRole('button', { name: 'Stop' }).click()
  await notebook.getByRole('button', { name: 'Close' }).click()
  await notebook.getByRole('button', { name: 'Discard' }).click()
  await expect(notebook).toHaveCount(0)
  expect(runs.at(-1)!.state).toBe('RUNNING')
  arrive()
  await expect.poll(() => runs.at(-1)!.state).toBe('INTERRUPTED')

  // After opening it again, the results are still there.
  await page.getByRole('link', { name: path.slice(8) }).click()
  await expect(notebook.getByRole('group', { name: 'Output of cell 3' }).getByText('There are more.')).toBeVisible()
  expect(refused).toEqual([])
})

test('a workspace file opens read-only', async ({ page }) => {
  await open(page, '/')
  const name = `report-${unique()}.sql`
  const path = `/Shared/${name}`
  const content = Buffer.from('select 42\r\n').toString('base64')
  expect((await page.request.post('/api/2.0/workspace/import', { data: { path, format: 'RAW', content } })).ok()).toBe(true)
  await open(page, '/notebooks?path=/Shared')
  const row = page.getByRole('listitem').filter({ hasText: name })
  await expect(row).toContainText('File')
  await row.getByRole('link', { name }).click()
  const dialog = page.getByRole('dialog', { name })
  await expect(dialog.getByRole('textbox')).toHaveAttribute('aria-readonly', 'true')
  await expect(dialog.getByRole('textbox')).toContainText('select 42')
  await expect(dialog.getByRole('button', { name: 'Run all' })).toHaveCount(0)
})

test('a notebook is run on a schedule', async ({ page }) => {
  const name = `Plan ${unique()}`
  await open(page, '/')
  const content = Buffer.from(JSON.stringify({ nbformat: 4, nbformat_minor: 5, metadata: {}, cells: [] })).toString('base64')
  expect((await page.request.post('/api/2.0/workspace/import', { data: { path: `/Shared/${name}`, format: 'JUPYTER', language: 'PYTHON', content } })).ok()).toBe(true)
  await page.route('**/api/2.1/clusters/*', (route) => route.fulfill({ json: route.request().url().includes('spark-versions') ? { versions: [] } : { clusters: [] } }))
  // This server has no compute, so nobody could run anything.
  await page.route('**/datawell/1/notebooks/*/runs', (route) => route.fulfill({ json: { may_run: true, sessions: [], runs: [] } }))
  let sent: Record<string, unknown> = {}
  await page.route('**/api/2.2/jobs/create', (route) => {
    sent = route.request().postDataJSON()
    return route.fulfill({ json: { job_id: 7 } })
  })
  await open(page, '/notebooks/open?' + new URLSearchParams({ path: `/Shared/${name}` }))
  await page.getByRole('button', { name: 'Run on a schedule' }).click()
  const form = page.getByRole('dialog', { name: 'New job' })
  await expect(form.getByLabel('Name', { exact: true })).toHaveValue(name)
  await checkPage(page)
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(page).toHaveURL(/\/jobs\/7/)
  expect(sent).toMatchObject({ name, tasks: [{ notebook_task: { notebook_path: `/Shared/${name}` } }], schedule: { quartz_cron_expression: '0 0 9 * * ?' } })
})
