import { expect, test, type Page } from '@playwright/test'
import { checkPage, open } from './helpers'

// The catalog and Spark aren't there in this test, so it answers for them.
const uc = '**/api/2.1/unity-catalog/'
async function pretend(page: Page, statements: string[]) {
  const answer = (path: string, body: unknown, status = 200) => page.route(uc + path, (route) => route.fulfill({ status, json: body }))
  await answer('catalogs?*', { catalogs: [{ name: 'main', comment: 'What the shop sells' }] })
  await answer('schemas?*', { schemas: [{ name: 'shop', full_name: 'main.shop' }] })
  await answer('tables?*', { tables: [{ name: 'orders', full_name: 'main.shop.orders', comment: 'One row for each <b>order</b>' }, { name: 'bikes', full_name: 'main.shop.bikes' }] })
  await page.route(uc + 'table-summaries?*', (route) => {
    const like = new URL(route.request().url()).searchParams.get('table_name_pattern')
    return route.fulfill({ json: { tables: like === '%ord%' ? [{ full_name: 'main.shop.orders' }] : [] } })
  })
  await answer('tables/main.shop.orders', {
    name: 'orders', catalog_name: 'main', schema_name: 'shop', full_name: 'main.shop.orders', owner: 'ada@example.com', data_source_format: 'DELTA', created_at: 1767139200000,
    columns: [{ name: 'id', type_text: 'int' }, { name: 'note', type_text: 'string', comment: 'What the customer said' }],
  })
  await answer('tables/main.shop.gone', { error_code: 'NOT_FOUND' }, 404)
  await answer('effective-permissions/TABLE/main.shop.orders*', { privilege_assignments: [
    { principal: 'ben@example.com', privileges: [{ privilege: 'SELECT' }, { privilege: 'USE_SCHEMA', inherited_from_name: 'main.shop', inherited_from_type: 'SCHEMA' }] },
  ] })
  await page.route('**/api/2.0/sql/warehouses?*', (route) => route.fulfill({ json: { warehouses: [{ id: 'w1' }] } }))
  const result = (names: string[], rows: (string | null)[][]) => ({ manifest: { schema: { columns: names.map((name) => ({ name })) } }, result: { data_array: rows } })
  await page.route('**/api/2.0/sql/statements', (route) => {
    const { statement } = route.request().postDataJSON() as { statement: string }
    statements.push(statement)
    const got = statement.startsWith('SELECT') ? result(['id', 'note'], [['1', '<img src=x onerror=alert(1)>'], ['2', null]])
      : statement.startsWith('DESCRIBE DETAIL') ? result(['sizeInBytes', 'numFiles', 'lastModified'], [['1540000', '3', '2026-12-31 05:06:07.1']])
        : result(['version', 'timestamp', 'userId', 'operation'], [['1', '2026-12-31 05:06:07.1', null, 'WRITE'], ['0', '2026-12-31 05:00:00', null, 'CREATE TABLE']])
    // The first one takes a moment.
    if (statements.length === 1) return route.fulfill({ json: { statement_id: 's1', status: { state: 'PENDING' } } })
    return route.fulfill({ json: { statement_id: 's2', status: { state: 'SUCCEEDED' }, ...got } })
  })
  await page.route('**/api/2.0/sql/statements/s1', (route) => route.fulfill({ json: { statement_id: 's1', status: { state: 'SUCCEEDED' }, ...result(['id', 'note'], [['1', '<img src=x onerror=alert(1)>'], ['2', null]]) } }))
}

test('someone finds a table and looks into it', async ({ page }) => {
  const statements: string[] = []
  await pretend(page, statements)
  await open(page, '/catalog')
  await page.getByRole('link', { name: 'main' }).click()
  await page.getByLabel('Find a table by name').fill('ord')
  await expect(page.getByRole('link', { name: 'shop.orders' })).toBeVisible()
  await page.getByLabel('Find a table by name').fill('nothing')
  await expect(page.getByText('No table has that in its name')).toBeVisible()
  await page.getByLabel('Find a table by name').fill('')
  await page.getByRole('link', { name: 'shop' }).click()
  await expect(page.getByText('One row for each <b>order</b>')).toBeVisible()
  await checkPage(page)

  await page.getByRole('link', { name: 'orders' }).click()
  const table = page.getByRole('dialog', { name: 'main.shop.orders' })
  await expect(table.getByText('What the customer said')).toBeVisible()
  await checkPage(page)
  await table.getByRole('tab', { name: 'Access' }).click()
  await expect(table.getByRole('row', { name: /USE_SCHEMA main\.shop/ })).toBeVisible()
  await expect(table.getByRole('row', { name: /SELECT This table/ })).toBeVisible()
  await checkPage(page)

  // Nothing runs until someone asks. What is in a table stays text.
  await table.getByRole('tab', { name: 'Sample rows' }).click()
  await expect(table.getByText('Look at some rows')).toBeVisible()
  expect(statements).toEqual([])
  await table.getByRole('button', { name: 'Show' }).click()
  await expect(table.getByText('<img src=x onerror=alert(1)>')).toBeVisible()
  await expect(table.getByRole('cell', { name: 'NULL' })).toBeVisible()
  await checkPage(page)
  await table.getByRole('tab', { name: 'Size and history' }).click()
  await expect(table.getByText('1.5 MB')).toBeVisible()
  await expect(table.getByRole('cell', { name: 'CREATE TABLE' })).toBeVisible()
  await checkPage(page)
  expect(statements).toEqual(['SELECT * FROM `main`.`shop`.`orders` LIMIT 100', 'DESCRIBE DETAIL `main`.`shop`.`orders`', 'DESCRIBE HISTORY `main`.`shop`.`orders` LIMIT 100'])
  await table.getByRole('button', { name: 'Close' }).click()
  await expect(page).toHaveURL(/\/catalog\?name=main\.shop$/)
})

test('the page says what is wrong', async ({ page }) => {
  await pretend(page, [])
  await open(page, '/catalog/open?name=main.shop.gone')
  await expect(page.getByRole('dialog').getByText('This isn’t in the catalog')).toBeVisible()
  await page.route('**/api/2.0/sql/statements', (route) => route.fulfill({ json: { statement_id: 's3', status: { state: 'FAILED', error: { message: '[NO] <i>Spark</i> says no' } } } }))
  await open(page, '/catalog/open?name=main.shop.orders')
  const table = page.getByRole('dialog', { name: 'main.shop.orders' })
  await table.getByRole('tab', { name: 'Sample rows' }).click()
  await table.getByRole('button', { name: 'Show' }).click()
  await expect(table.getByText('[NO] <i>Spark</i> says no')).toBeVisible()
  await checkPage(page)
})

test('without a catalog, the page says so', async ({ page }) => {
  await open(page, '/catalog')
  await expect(page.getByText('The catalog can’t be reached')).toBeVisible()
  await checkPage(page)
})

test('the page works on a phone, in Hebrew and in the dark', async ({ page }) => {
  await pretend(page, [])
  await page.setViewportSize({ width: 360, height: 740 })
  await open(page, '/catalog/open?name=main.shop.orders', 'he', 'dark')
  const table = page.getByRole('dialog')
  await table.getByRole('tab').nth(1).click()
  await table.getByRole('button').last().click()
  await expect(table.getByRole('cell', { name: 'NULL' })).toBeVisible()
  await checkPage(page)
})
