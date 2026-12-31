import { expect, test } from '@playwright/test'
import { password } from './setup'
import { checkPage, open } from './helpers'

test.describe('signed out', () => {
  test.use({ storageState: { cookies: [], origins: [] } })

  test('signing in shows the empty app', async ({ page }) => {
    await open(page, '/')
    await expect(page).toHaveURL('/sign-in')
    await page.getByLabel('Email address').fill(process.env.E2E_EMAIL!)
    await page.getByLabel('Password').fill('not the password')
    await page.getByRole('button', { name: 'Sign in' }).click()
    await expect(page.getByText('The email address or password is wrong.')).toBeVisible()
    await page.getByLabel('Password').fill(password)
    await page.getByRole('button', { name: 'Sign in' }).click()
    await expect(page).toHaveURL('/')
    await expect(page.getByText('You can browse tables, run SQL and write notebooks. Running notebooks and jobs comes next.')).toBeVisible()
    await expect(page.getByText('Preview: not ready for production.')).toBeVisible()
    for (const name of ['Notebooks', 'SQL editor', 'Jobs', 'Catalog']) {
      await page.getByRole('navigation').getByRole('link', { name }).click()
      await expect(page.getByRole('heading', { level: 1, name })).toBeVisible()
      await expect(page.getByRole('navigation').getByRole('link', { name, exact: true })).toHaveAttribute('aria-current', 'page')
    }
    await expect(page.getByRole('button', { name: 'Your account' })).toContainText('Ada Bello')

    // Only this session ends: the other tests share the one of the setup.
    await page.getByRole('button', { name: 'Your account' }).click()
    await page.getByRole('menuitem', { name: 'Sign out' }).click()
    await expect(page).toHaveURL(/\/sign-in/)
  })

  test('after signing in, the page that was asked for opens', async ({ page }) => {
    await open(page, '/administration/groups')
    await page.getByLabel('Email address').fill(process.env.E2E_EMAIL!)
    await page.getByLabel('Password').fill(password)
    await page.getByRole('button', { name: 'Sign in' }).click()
    await expect(page.getByRole('dialog').getByRole('tab', { name: 'Groups' })).toHaveAttribute('aria-selected', 'true')
  })
})

for (const [locale, theme] of [['en', 'light'], ['en', 'dark'], ['de', 'light'], ['he', 'dark']] as const) {
  for (const width of [1280, 390]) {
    test(`pages fit and are accessible in ${locale}, ${theme}, ${width} wide`, async ({ page }) => {
      await page.setViewportSize({ width, height: 800 })
      for (const path of ['/', '/notebooks', '/account', '/administration/people', '/administration/groups', '/administration/sign-in', '/administration/email', '/administration/packages', '/nowhere']) {
        await test.step(path, async () => {
          await open(page, path, locale, theme)
          if (/account|admin/.test(path)) await expect(page.locator('dialog[open]')).toBeVisible()
          await checkPage(page)
        })
      }
    })
  }
}
