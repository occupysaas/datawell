import { execFileSync } from 'node:child_process'
import { expect, test, type Page } from '@playwright/test'
import { checkPage, open } from './helpers'
import { password } from './setup'

// Saved queries, on the real server. Nothing runs here, so it needs no Spark.
const editor = (page: Page) => page.getByRole('textbox', { name: 'Query' })
async function write(page: Page, text: string) {
  await editor(page).click()
  await page.keyboard.press('ControlOrMeta+a')
  await page.keyboard.press('Delete')
  await page.keyboard.type(text)
}
async function action(page: Page, name: string) {
  await page.getByRole('button', { name: /^Actions for/ }).click()
  await page.getByRole('menuitem', { name }).click()
}
async function save(page: Page, name: string) {
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Save query' })
  await dialog.getByLabel('Name').fill(name)
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('heading', { level: 1, name })).toBeVisible()
}

test('someone saves a query, changes it, deletes it and takes it back', async ({ page }) => {
  const name = `Sales ${Date.now()}`
  await open(page, '/sql')
  await write(page, 'SELECT 1')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  const form = page.getByRole('dialog', { name: 'Save query' })
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(form.getByText('Enter a name of 1 to 255 characters.')).toBeVisible()
  await checkPage(page)
  await form.getByLabel('Name').fill(name)
  await form.getByLabel('Description').fill('Per day')
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('heading', { level: 1, name })).toBeVisible()
  await expect(page).toHaveURL(/\/sql\/[0-9a-f-]{36}$/)
  await expect(page.getByText('Per day')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeDisabled()
  await checkPage(page)

  await write(page, 'SELECT 2')
  // Leaving asks first, and staying loses nothing.
  await page.getByRole('button', { name: 'New query' }).click()
  await page.getByRole('button', { name: 'Keep editing' }).click()
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()
  await page.reload()
  await expect(editor(page)).toHaveText('SELECT 2')

  // A new name doesn't save the text that is being written.
  await write(page, 'SELECT 3')
  await action(page, 'Name and description')
  await page.getByRole('dialog').getByLabel('Name').fill(name + ' b')
  await page.getByRole('dialog').getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('heading', { level: 1, name: name + ' b' })).toBeVisible()
  await expect(editor(page)).toHaveText('SELECT 3')
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeEnabled()
  await action(page, 'Save a copy')
  await page.getByRole('dialog').getByLabel('Name').fill(name + ' copy')
  await page.getByRole('dialog').getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('heading', { level: 1, name: name + ' copy' })).toBeVisible()

  await action(page, 'Delete')
  await page.getByRole('dialog', { name: 'Delete query' }).getByRole('button', { name: 'Delete' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'SQL editor' })).toBeFocused()
  await expect(editor(page)).toHaveText('')
  await page.getByRole('button', { name: 'Saved queries' }).click()
  const list = page.getByRole('dialog', { name: 'Saved queries' })
  await list.getByRole('searchbox').fill(name)
  await expect(list.getByRole('link')).toHaveText([name + ' b'])
  await checkPage(page)
  await list.getByRole('tab', { name: 'Trash' }).click()
  await expect(list.getByText(name + ' copy')).toBeVisible()
  await checkPage(page)
  await list.getByRole('button', { name: 'Take back' }).click()
  await expect(list.getByText('No query has that in its name')).toBeVisible()
  await list.getByRole('tab', { name: 'Yours' }).click()
  await list.getByRole('link', { name: name + ' copy' }).click()
  await expect(editor(page)).toHaveText('SELECT 3')
})

test('a query is shared, used and changed by two people', async ({ page, browser }) => {
  const name = `Stock ${Date.now()}`
  const email = `mei-${Date.now()}@example.com`
  execFileSync('../datawell', ['add-user', '-email', email, '-name', 'Mei Tanaka'], { input: password })
  const context = await browser.newContext({ storageState: { cookies: [], origins: [] } })
  const other = await context.newPage()
  expect((await other.request.post('/datawell/1/session', { data: { email, password } })).ok()).toBe(true)

  await open(page, '/sql')
  await write(page, 'SELECT 1')
  await save(page, name)
  await open(other, new URL(page.url()).pathname)
  await expect(other.getByText('Not found')).toBeVisible()
  await checkPage(other)

  await action(page, 'Share')
  const dialog = page.getByRole('dialog', { name: 'Share' })
  await dialog.getByRole('button', { name: 'Share' }).click()
  await expect(dialog.getByText('Enter the email address of someone with an account here.')).toBeVisible()
  await dialog.getByLabel('Email address').fill('nobody@example.com')
  await dialog.getByRole('button', { name: 'Share' }).click()
  await expect(dialog.getByText('Enter the email address of someone with an account here.')).toBeVisible()
  await dialog.getByLabel('Email address').fill(email)
  await dialog.getByRole('button', { name: 'Share' }).click()
  await expect(dialog.getByText(`Shared with ${email}.`)).toBeVisible()
  await expect(dialog.getByRole('button', { name: 'Stop sharing' })).toHaveCount(1) // not for the owner
  await checkPage(page)

  await open(other, '/sql')
  await other.getByRole('button', { name: 'Saved queries' }).click()
  await other.getByRole('tab', { name: 'Shared with you' }).click()
  await other.getByRole('link', { name }).click()
  await expect(editor(other)).toHaveText('SELECT 1')
  await expect(other.getByText('You can use this query, but not change it.')).toBeVisible()
  await expect(other.getByRole('button', { name: 'Save', exact: true })).toHaveCount(0)
  await checkPage(other)

  await dialog.getByLabel('Email address').fill(email)
  await dialog.getByLabel('Right').selectOption('Can edit')
  await dialog.getByRole('button', { name: 'Share' }).click()
  await expect(dialog.getByRole('listitem').filter({ hasText: email })).toContainText('Can edit')
  await other.reload()
  await write(other, 'SELECT 22')
  await other.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(other.getByText('Saved', { exact: true })).toBeVisible()
  await dialog.getByRole('button', { name: 'Close' }).click()
  await write(page, 'SELECT 33')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText('Someone changed this query since you opened it.')).toBeVisible()
  await expect(editor(page)).toHaveText('SELECT 33')
  await checkPage(page)

  await action(page, 'Share')
  await dialog.getByLabel('Share with').selectOption('Everyone')
  await dialog.getByRole('button', { name: 'Share' }).click()
  await expect(dialog.getByText('Shared with Everyone.')).toBeVisible()
  const stop = (who: string) => dialog.getByRole('listitem').filter({ hasText: who }).getByRole('button', { name: 'Stop sharing' })
  // While one is being removed, the other can't be clicked in vain.
  let go = () => {}
  const wait = new Promise<void>((resolve) => (go = resolve))
  await page.route('**/datawell/1/sharing/queries/*', async (route) => { await wait; await route.continue() })
  await stop('Everyone').click()
  await expect(stop(email)).toBeDisabled()
  go()
  await stop(email).click()
  await expect(dialog.getByRole('button', { name: 'Stop sharing' })).toHaveCount(0)
  await other.reload()
  await expect(other.getByText('Not found')).toBeVisible()
  await context.close()
})

test('saved queries work on a phone, in Hebrew and in the dark', async ({ page }) => {
  await page.setViewportSize({ width: 360, height: 740 })
  const made = await page.request.post('/api/2.0/sql/queries', { data: { query: { display_name: `מכירות ${'x'.repeat(80)}`, query_text: 'SELECT :day', description: 'a\nb', parameters: [{ name: 'day', text_value: { value: 'Monday' } }] } } })
  const { id } = await made.json() as { id: string }
  await open(page, `/sql/${id}`, 'he', 'dark')
  await expect(page.getByText('לשאילתה הזו יש פרמטרים')).toBeVisible()
  await expect(page.getByRole('button', { name: 'הרצה' })).toBeDisabled()
  await checkPage(page)
  // A copy keeps the parameters, unless someone changed the query since.
  const copy = async (name: string) => {
    await page.getByRole('button', { name: /^פעולות עבור/ }).click()
    await page.getByRole('menuitem', { name: 'שמירת עותק' }).click()
    await page.getByRole('dialog').getByLabel('שם').fill(name)
    await page.getByRole('dialog').getByRole('button', { name: 'שמירה' }).click()
  }
  await copy('one')
  await expect(page.getByRole('heading', { level: 1, name: 'one' })).toBeVisible()
  await expect(page.getByText('לשאילתה הזו יש פרמטרים')).toBeVisible()
  const copied = new URL(page.url()).pathname.split('/').pop()!
  await page.request.patch(`/api/2.0/sql/queries/${copied}`, { data: { update_mask: 'parameters', query: { parameters: [] } } })
  await copy('two')
  await expect(page.getByText('מישהו שינה את השאילתה')).toBeVisible()
  await page.getByRole('dialog').getByRole('button', { name: 'ביטול' }).click()
  await page.locator('dialog[open] footer button').last().click() // discards it
  await page.getByRole('button', { name: /^פעולות עבור/ }).click()
  await page.getByRole('menuitem', { name: 'שיתוף' }).click()
  await checkPage(page)
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: 'שאילתות שמורות' }).click()
  await checkPage(page)
})

test('what belongs to one query never happens to another', async ({ page }) => {
  const ids: string[] = []
  for (const name of ['First', 'Second']) {
    const made = await page.request.post('/api/2.0/sql/queries', { data: { query: { display_name: `${name} ${Date.now()}`, query_text: name } } })
    ids.push((await made.json() as { id: string }).id)
  }
  await open(page, `/sql/${ids[1]}`)
  await expect(editor(page)).toHaveText('Second')
  // Not with a new page load, so that the same page shows both.
  await page.getByRole('button', { name: 'Saved queries' }).click()
  await page.locator(`a[href="/sql/${ids[0]}"]`).click()
  await expect(editor(page)).toHaveText('First')
  // A form about the first one goes away with it.
  await action(page, 'Name and description')
  await page.goBack()
  await expect(editor(page)).toHaveText('Second')
  await expect(page.getByRole('dialog')).toHaveCount(0)

  // Deleting takes long, and meanwhile someone writes in the other one.
  let go = () => {}
  const wait = new Promise<void>((resolve) => (go = resolve))
  await page.route(`**/api/2.0/sql/queries/${ids[1]}`, async (route) => { await wait; await route.continue() })
  await action(page, 'Delete')
  await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Close' }).click()
  await page.goForward()
  await expect(editor(page)).toHaveText('First')
  await write(page, 'being written')
  const gone = page.waitForResponse((answer) => answer.request().method() === 'DELETE')
  go()
  await gone
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeEnabled()
  await expect(editor(page)).toHaveText('being written')

  // Taking the open one back keeps what is being written.
  await page.request.delete(`/api/2.0/sql/queries/${ids[0]}`)
  await page.getByRole('button', { name: 'Saved queries' }).click()
  await page.getByRole('tab', { name: 'Trash' }).click()
  await page.getByRole('listitem').filter({ hasText: 'First' }).getByRole('button', { name: 'Take back' }).first().click()
  await page.getByRole('dialog').getByRole('button', { name: 'Close' }).click()
  await expect(editor(page)).toHaveText('being written')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText('Saved', { exact: true })).toBeVisible()

  // Writing on while the open one is being deleted loses nothing either.
  let finish = () => {}
  const until = new Promise<void>((resolve) => (finish = resolve))
  await page.route(`**/api/2.0/sql/queries/${ids[0]}`, async (route) => { await until; await route.continue() })
  await action(page, 'Delete')
  await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Close' }).click()
  await write(page, 'written later')
  finish()
  await expect(page.getByText('This query is in the trash.')).toBeVisible()
  await expect(editor(page)).toHaveText('written later')
})
