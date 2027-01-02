import { expect, test, type Page } from '@playwright/test'
import { checkPage, open } from './helpers'

const value = 'TOPSECRET\nsecond line'
const dialog = (page: Page) => page.getByRole('dialog').last()
/** A scope of its own for each test, with the real server. */
const unique = (name: string) => `${name}-${Date.now()}-${test.info().workerIndex}`

test('making a scope, and saving, replacing, sharing and deleting a secret', async ({ page }) => {
  const scope = unique('sales')
  const answers: string[] = []
  page.on('response', async (response) => { if (response.url().includes('/secrets')) answers.push(await response.text().catch(() => '')) })
  await open(page, '/secrets')
  await checkPage(page)

  await page.getByRole('button', { name: 'New scope' }).click()
  await page.getByLabel('Name').fill('not a name')
  await page.getByLabel('Name').press('Enter')
  await expect(dialog(page).getByRole('alert').filter({ hasText: 'Use 1 to 128 letters' })).toHaveText('Use 1 to 128 letters from A to Z, digits and these signs: . _ - @')
  await expect(page.getByLabel('Name')).toBeFocused()
  await page.getByLabel('Name').fill(scope)
  await checkPage(page)
  await page.getByLabel('Name').press('Enter')
  await expect(page).toHaveURL(`/secrets?scope=${scope}`)
  await expect(page.getByText('This scope has no secrets yet.')).toBeVisible()
  await checkPage(page)

  await page.getByRole('button', { name: 'Add secret' }).click()
  await page.getByLabel('Name').fill('salt')
  const field = page.getByRole('textbox', { name: 'Value' })
  await field.fill('abc')
  await expect(page.getByText('This value is too short')).toBeVisible()
  await field.fill(value)
  await expect(page.getByText('This value is too short')).toBeHidden()
  // Dots, as in a field for a password.
  expect(await field.evaluate((e) => getComputedStyle(e).getPropertyValue('-webkit-text-security'))).toBe('disc')
  await expect(field).toHaveAttribute('spellcheck', 'false')
  await checkPage(page)
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('The secret is saved.')).toBeVisible()
  await expect(page.getByText(`dbutils.secrets.get("${scope}", "salt")`)).toBeVisible()
  await checkPage(page)
  // What came back never has the value, but the documented operation for programs does.
  expect(answers.join('')).not.toContain('TOPSECRET')
  const read = async () => Buffer.from((await (await page.request.get(`/api/2.0/secrets/get?scope=${scope}&key=salt`)).json()).value, 'base64').toString()
  expect(await read()).toBe(value)

  // A second one with the same name would replace it unseen.
  await page.getByRole('button', { name: 'Add secret' }).click()
  await page.getByLabel('Name').fill('SALT')
  await page.getByRole('textbox', { name: 'Value' }).fill('other value')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('This name is taken.')).toBeVisible()
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: 'Discard' }).click()
  expect(await read()).toBe(value)
  await page.getByRole('button', { name: 'Replace value' }).click()
  await expect(page.getByRole('textbox', { name: 'Value' })).toHaveValue('')
  await page.getByRole('textbox', { name: 'Value' }).fill('new value')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('textbox', { name: 'Value' })).toBeHidden()
  expect(await read()).toBe('new value')

  await page.getByRole('tab', { name: 'Access' }).click()
  await page.getByRole('button', { name: 'Share', exact: true }).click()
  const share = dialog(page).getByRole('button', { name: 'Share', exact: true })
  await page.getByLabel('Email address or application ID').fill('nobody@example.com')
  await share.click()
  await expect(page.getByText('Enter the email address of someone with an account here')).toBeVisible()
  // Everyone is a group, and sharing with it has a question of its own.
  await page.getByLabel('Email address or application ID').fill('users')
  await share.click()
  await expect(page.getByText('Enter the email address of someone with an account here')).toBeVisible()
  await page.getByLabel('Share with').selectOption({ label: 'Everyone' })
  await expect(share).toBeDisabled()
  await page.getByLabel('Everyone with an account here may use these secrets').check()
  await checkPage(page)
  await share.click()
  const everyone = page.getByRole('listitem').filter({ hasText: 'Everyone' })
  await expect(everyone).toContainText('Can use')
  await checkPage(page)
  // Nobody takes their own access away by accident.
  await expect(page.getByRole('button', { name: 'Stop sharing' })).toHaveCount(1)
  await everyone.getByRole('button', { name: 'Stop sharing' }).click()
  await checkPage(page)
  await dialog(page).getByRole('button', { name: 'Stop sharing' }).click()
  await expect(everyone).toHaveCount(0)

  await page.getByRole('tab', { name: 'Secrets' }).click()
  await page.getByRole('button', { name: 'Delete', exact: true }).click()
  await expect(dialog(page)).toContainText('DataWell can’t tell which ones do.')
  await dialog(page).getByRole('button', { name: 'Delete', exact: true }).click()
  await expect(page.getByText('This scope has no secrets yet.')).toBeVisible()
  await page.getByRole('button', { name: 'Delete this scope' }).click()
  await dialog(page).getByRole('button', { name: 'Delete', exact: true }).click()
  await expect(page).toHaveURL('/secrets')
  await expect(page.getByRole('link', { name: scope })).toHaveCount(0)
})

test('while the page catches up, nothing else can begin or get lost', async ({ page }) => {
  const scope = unique('slow')
  await page.request.post('/api/2.0/secrets/scopes/create', { data: { scope } })
  await open(page, `/secrets?scope=${scope}`)
  await page.getByRole('button', { name: 'Add secret' }).click()
  await page.getByLabel('Name').fill('one')
  const field = page.getByRole('textbox', { name: 'Value' })
  await field.fill('the value')
  let go = () => {}
  const wait = new Promise<void>((resolve) => (go = resolve))
  await page.route('**/datawell/1/secrets/scope?*', async (route) => { await wait; await route.continue() })
  const reading = page.waitForRequest('**/datawell/1/secrets/scope?*')
  await page.getByRole('button', { name: 'Save' }).click()
  await reading
  await expect(field).toHaveAttribute('readonly')
  await page.keyboard.press('Escape')
  await expect(field).toBeVisible()
  go()
  await expect(field).toBeHidden()
  await expect(page.getByText(`dbutils.secrets.get("${scope}", "one")`)).toBeVisible()
})

/** A made-up scope, for what a person with fewer rights or another server sees. */
async function pretend(page: Page, level: string, ready = true, secrets = 1) {
  await page.route('**/datawell/1/secrets', (route) => route.fulfill({ json: { mayAdd: level === 'MANAGE', scopes: Array.from({ length: 101 }, (_, i) => ({ name: `scope-${i}`, level, secrets })) } }))
  await page.route('**/datawell/1/secrets/scope?*', (route) => route.fulfill({ json: {
    name: 'scope-0', level, ready, secrets: Array.from({ length: secrets }, (_, i) => ({ key: `key-${i}`, updated: '2027-01-01T11:00:00Z' })),
    access: level === 'MANAGE' ? [{ principal: 'mei@example.com', name: 'Mei', everyone: false, group: false, level: 'READ' }] : undefined,
  } }))
}

test('who may only use a scope sees no buttons to change it', async ({ page }) => {
  await pretend(page, 'READ', true, 150)
  await open(page, '/secrets')
  await expect(page.getByRole('button', { name: 'New scope' })).toHaveCount(0)
  await expect(page.getByRole('status')).toHaveText('1–100 of 101')
  await page.getByRole('link', { name: 'scope-0', exact: true }).click()
  await expect(page.getByText('key-99')).toHaveCount(2) // its name and the code
  await expect(page.getByText('key-100')).toHaveCount(0)
  await dialog(page).getByRole('button', { name: 'Next page' }).click()
  await expect(page.getByText('key-149')).toHaveCount(2)
  for (const name of ['Add secret', 'Replace value', 'Delete', 'Delete this scope']) await expect(page.getByRole('button', { name, exact: true })).toHaveCount(0)
  await expect(page.getByRole('tab', { name: 'Access' })).toHaveCount(0)
})

test('access that could not be taken away does not look as if it was', async ({ page }) => {
  await pretend(page, 'MANAGE')
  await page.route('**/datawell/1/secrets/access', (route) => route.fulfill({ status: 404, json: {} }))
  await open(page, '/secrets?scope=scope-0')
  await page.getByRole('tab', { name: 'Access' }).click()
  await page.getByRole('button', { name: 'Stop sharing' }).click()
  await dialog(page).getByRole('button', { name: 'Stop sharing' }).click()
  await expect(dialog(page).getByRole('alert')).not.toBeEmpty()
  await expect(page.getByText('This access is removed.')).toHaveCount(0)
})

test('without the key of the server, the page says what to do', async ({ page }) => {
  await pretend(page, 'MANAGE', false)
  await open(page, '/secrets?scope=scope-0')
  await expect(page.getByText('DATAWELL_ENCRYPTION_KEY')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Add secret' })).toBeDisabled()
  await expect(page.getByRole('button', { name: 'Delete', exact: true })).toBeEnabled()
})

test('a scope that is not there, and a server that does not answer', async ({ page }) => {
  await open(page, `/secrets?scope=${unique('none')}`)
  await expect(page.getByText('This scope doesn’t exist, or you may not see it.')).toBeVisible()
  await checkPage(page)
  await page.keyboard.press('Escape')
  await expect(page).toHaveURL('/secrets')
  await page.route('**/datawell/1/secrets', (route) => route.abort())
  await page.reload()
  await expect(page.getByRole('button', { name: 'Try again' })).toBeVisible()
})

for (const [locale, theme, width] of [['he', 'dark', 1280], ['de', 'light', 320], ['fr', 'dark', 320]] as const) {
  test(`the pages in ${locale}, ${theme}, ${width} wide`, async ({ page }) => {
    await page.setViewportSize({ width, height: 800 })
    await pretend(page, 'MANAGE')
    await open(page, '/secrets', locale, theme)
    await checkPage(page)
    await open(page, '/secrets?scope=scope-0', locale, theme)
    await checkPage(page)
    await page.getByRole('tab').nth(1).click()
    await expect(page.getByText('mei@example.com')).toBeVisible()
    await checkPage(page)
  })
}
