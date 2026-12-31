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
  const cells = [{ cell_type: 'code', id: 'a', metadata: {}, execution_count: 1, source: '%sql\nSELECT 1', outputs: [{ output_type: 'display_data', metadata: {}, data: { 'text/html': '<b>bold</b>' } }, { output_type: 'stream', name: 'stdout', text: 'plain' }] }]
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
  await open(reader, `/notebooks/open?path=${encodeURIComponent(path)}`)
  const notebook = reader.getByRole('dialog', { name: `Read ${id}` })
  await expect(notebook.getByText('You can read this notebook, but not change it.')).toBeVisible()
  await expect(notebook.getByText('Output that can’t be shown yet: text/html')).toBeVisible()
  await expect(notebook.getByText('plain', { exact: true })).toBeVisible()
  await expect(notebook.getByRole('button')).toHaveCount(1) // the X
  await notebook.getByRole('textbox').click()
  await reader.keyboard.type('x')
  await expect(notebook.getByRole('textbox')).not.toContainText('x')
  await checkPage(reader)
  await context.close()
})
