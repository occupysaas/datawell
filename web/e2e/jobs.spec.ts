import { expect, test, type Page } from '@playwright/test'
import { checkPage, open } from './helpers'

const base = '**/datawell/1/jobs'
const started = '2027-01-01T11:00:00Z'
const ended = '2027-01-01T11:04:00Z'
const schedule = { timezone_id: 'Europe/Berlin', quartz_cron_expression: '0 0 12 * * ?', pause_status: 'UNPAUSED' }

async function pretend(page: Page, level = 'CAN_VIEW') {
  const job = { job_id: 1, name: 'Nightly sales', level, account: 'Ada', next: started, attention: '' }
  const tasks = [{ task_key: 'load' }, { task_key: 'report', depends_on: [{ task_key: 'load' }] }]
  const details = { ...job, sources: [], state: 'old', settings: { schedule, tasks } }
  const run = { run_id: 7, started, ended, state: 'FAILED', trigger: 'PERIODIC', failed: 'load' }
  const seen = { outputs: 0, reads: 0, writes: [] as unknown[], repairs: [] as unknown[], running: false }
  await page.route(base + '?*', route => {
    const name = new URL(route.request().url()).searchParams.get('name')
    return route.fulfill({ json: { jobs: name === 'absent' ? [] : [job], total: name === 'absent' ? 0 : 1 } })
  })
  await page.route(base + '/1', route => {
    if (route.request().method() === 'PUT') {
      seen.writes.push(route.request().postDataJSON())
      details.state = 'new'
      return route.fulfill({ status: 409, json: {} })
    }
    return route.fulfill({ json: details })
  })
  await page.route(base + '/1/runs?*', route => route.fulfill({ json: { runs: [run], total: 1 } }))
  await page.route('**/api/2.2/jobs/run-now', route => route.fulfill({ json: { run_id: 7 } }))
  await page.route(base + '/runs/7/details', route => {
    seen.reads++
    const active = seen.running && seen.reads === 1
    const attempt = { step_id: 9, attempt: 0, state: active ? 'RUNNING' : 'FAILED', message: active ? '' : 'Table gone' }
    return route.fulfill({ json: {
      ...job, ...run, state: attempt.state, ended: active ? undefined : ended, latest_repair: 0,
      steps: [
        { task_key: 'load', depends_on: [], tries: [attempt] },
        { task_key: 'report', depends_on: ['load'], tries: active ? [] : [{ step_id: 10, state: 'UPSTREAM_FAILED' }] },
      ], parameters: [{ name: 'region', value: 'east' }],
    } })
  })
  await page.route(base + '/runs/7/messages', route => route.fulfill({ json: {
    messages: [{ when: started, event: 'jobs.on_start', destination: 'Sales', status: 'sent' }],
  } }))
  await page.route(base + '/runs/7/steps/9/outputs*', route => {
    seen.outputs++
    const html = '<script>document.title="unsafe"</script><iframe src="/unsafe"></iframe><a href="/unsafe">link</a><b>safe text</b>'
    const more = !new URL(route.request().url()).searchParams.has('after')
    const output = more ? { kind: 'html', html } : { kind: 'text', text: 'last cell' }
    return route.fulfill({ json: { cells: [{ cell: more ? 0 : 1, outputs: [output] }], more } })
  })
  await page.route('**/api/2.2/jobs/runs/repair', route => {
    seen.repairs.push(route.request().postDataJSON())
    return route.fulfill({ json: { repair_id: 1 } })
  })
  return seen
}

test('a viewer follows the steps by keyboard and opens safe output on demand', async ({ page }) => {
  const seen = await pretend(page)
  await open(page, '/jobs')
  const search = page.getByRole('searchbox')
  await search.fill('absent')
  await expect(page.getByText('No jobs found')).toBeVisible()
  await search.fill('sales')
  const job = page.getByRole('link', { name: 'Nightly sales' })
  await expect(job).toBeVisible()
  await expect(page.getByRole('button', { name: 'Start' })).toHaveCount(0)
  await checkPage(page)
  await job.press('Enter')
  const dialog = page.getByRole('dialog')
  await dialog.getByRole('tab', { name: 'Runs' }).press('ArrowRight')
  await expect(page).toHaveURL('/jobs/1/steps')
  await expect(dialog.getByText('Waits for load')).toBeVisible()
  await checkPage(page)
  await dialog.getByRole('tab', { name: 'Steps' }).press('ArrowLeft')
  await dialog.getByRole('link', { name: /#7/ }).press('Enter')
  await expect(page.getByText('Table gone')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Repair' })).toHaveCount(0)
  await expect(page.getByText(/Sales · Sent/)).toBeVisible()
  expect(seen.outputs).toBe(0)
  await page.getByRole('button', { name: 'load', exact: true }).press('Enter')
  await expect(dialog.getByText('safe text')).toBeVisible()
  await expect(dialog.locator('script,iframe,a')).toHaveCount(0)
  await expect(page).not.toHaveTitle('unsafe')
  await dialog.getByRole('button', { name: 'Show more' }).click()
  await expect(dialog.getByText('last cell')).toBeVisible()
  await checkPage(page)
})

test('a starter sees a run finish and confirms the steps to repair', async ({ page }) => {
  const seen = await pretend(page, 'CAN_MANAGE_RUN')
  seen.running = true
  await open(page, '/jobs/1', 'en', 'dark')
  const dialog = page.getByRole('dialog')
  await dialog.getByRole('button', { name: 'Start' }).click()
  await expect(page.getByRole('button', { name: 'Cancel' })).toBeVisible()
  await expect(page.getByText('Table gone')).toBeVisible({ timeout: 30000 })
  await checkPage(page)
  await page.getByRole('button', { name: 'Repair' }).click()
  await expect(dialog.getByText('load')).toBeVisible()
  await expect(dialog.getByText('report')).toBeVisible()
  expect(seen.repairs).toEqual([])
  await dialog.getByRole('button', { name: 'Repair' }).click()
  await expect(dialog).toHaveCount(0)
  expect(seen.repairs).toEqual([{ run_id: 7, latest_repair_id: 0, rerun_all_failed_tasks: true }])
})

test('a manager reloads after a conflict', async ({ page }) => {
  const seen = await pretend(page, 'CAN_MANAGE')
  await open(page, '/jobs/1')
  const pause = page.getByRole('button', { name: 'Pause' })
  await pause.click()
  await expect(page.getByText(/Someone changed this job/)).toBeVisible()
  await pause.click()
  await expect(pause).toBeEnabled()
  expect(seen.writes).toEqual(['old','new'].map(state => ({ state, set: { schedule: { ...schedule, pause_status: 'PAUSED' } } })))
})

test('steps fit a narrow screen in Hebrew', async ({ page }) => {
  await pretend(page)
  await page.setViewportSize({ width: 360, height: 720 })
  await open(page, '/jobs/1/steps', 'he', 'dark')
  await expect(page.locator('html')).toHaveAttribute('dir', 'rtl')
  await expect(page.getByRole('button', { name: 'report' })).toBeVisible()
  await checkPage(page)
})

for (const status of [403,404]) test('unavailable job and run ' + status, async ({ page }) => {
  await pretend(page)
  await page.route(base + '/8*', route => route.fulfill({ status, json: {} }))
  await page.route(base + '/8/runs*', route => route.fulfill({ status, json: {} }))
  await page.route(base + '/runs/8/details', route => route.fulfill({ status, json: {} }))
  for (const path of ['/jobs/8','/jobs/1/runs/8']) {
    await open(page, path)
    await expect(page.getByText('Not found or you don’t have access')).toBeVisible()
  }
})
