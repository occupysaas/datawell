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

test('make a job by keyboard and open it', async ({ page }) => {
  await pretend(page)
  await page.route('**/datawell/1/workspace/find?*', r => r.fulfill({ json: { paths: ['/Sales'], more: false } }))
  await page.route(base + '/times', r => r.fulfill({ json: { next: [started] } }))
  const made: unknown[] = []
  await page.route('**/api/2.2/jobs/create', r => {
    made.push(r.request().postDataJSON())
    return r.fulfill({ json: { job_id: 1 } })
  })
  await open(page, '/jobs')
  await page.getByRole('button', { name: 'New job' }).press('Enter')
  const form = page.getByRole('dialog')
  await form.getByLabel('Name', { exact: true }).fill('Nightly sales')
  const notebook = form.getByRole('combobox', { name: 'Notebook' })
  await notebook.fill('sales')
  await expect(form.getByRole('option', { name: '/Sales' })).toBeVisible()
  await notebook.press('ArrowDown')
  await notebook.press('Enter')
  await form.getByLabel('When').selectOption('daily')
  await expect(form.getByRole('status').filter({ hasText: 'Next start' })).toBeVisible()
  const failures = form.getByLabel(/Email on failure/)
  await expect(failures).not.toHaveValue('')
  await failures.fill('')
  await checkPage(page)
  await form.getByRole('button', { name: 'Save' }).press('Enter')
  await expect(page).toHaveURL('/jobs/1')
  expect(made).toEqual([{ name: 'Nightly sales', tasks: [{ task_key: 'first', notebook_task: { notebook_path: '/Sales' } }],
    schedule: { timezone_id: expect.any(String), quartz_cron_expression: '0 0 9 * * ?' } }])
})

const source = { task_key: 'load', object_id: '42', kind: 'notebooks', label: '/Sales', version: 3, by: 'Sam', at: started, problem: 'changed' }
const managed = {
  job_id: 1, name: 'Sales', level: 'CAN_MANAGE', account: 'Ada', decides: false, state: 'old', sources: [source],
  settings: { name: 'Sales', schedule, tags: { region: 'north' }, tasks: [{ task_key: 'load', notebook_task: { notebook_path: '/Sales', base_parameters: { day: '1' } } }] },
}

test('manager keeps a draft after conflict and cannot edit or confirm work', async ({ page }) => {
  const seen = await pretend(page, 'CAN_MANAGE')
  await page.route(base + '/1', r => r.request().method() === 'GET' ? r.fulfill({ json: managed }) : r.fallback())
  await page.route(base + '/times', r => r.fulfill({ json: { next: [started] } }))
  await open(page, '/jobs/1/settings')
  await expect(page.getByText(/Only the account/)).toBeVisible()
  await expect(page.getByRole('button', { name: /Confirm version/ })).toHaveCount(0)
  await page.getByRole('button', { name: 'Edit settings' }).click()
  const form = page.getByRole('dialog', { name: 'Edit settings' })
  await expect(form.getByText('Add parameter')).toHaveCount(0)
  const field = form.getByLabel('Name', { exact: true })
  await field.fill('Renamed')
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(form.getByText(/Someone else saved/)).toBeVisible()
  await expect(field).toHaveValue('Renamed')
  await form.getByRole('button', { name: 'Close' }).click()
  await page.getByRole('button', { name: 'Keep editing' }).click()
  await expect(field).toHaveValue('Renamed')
  await form.getByText('Load again').click()
  expect(seen.writes).toEqual([{ state: 'old', set: { name: 'Renamed' }, remove: [] }])
  await page.getByRole('tab', { name: 'Steps' }).click()
  await expect(page.getByText('load · /Sales').first()).toBeVisible()
  await expect(page.getByRole('button', { name: /^(load|Add step)$/ })).toHaveCount(0)
})

test('takeover reviews each snapshot and confirmation names only the displayed version', async ({ page }) => {
  await pretend(page)
  let preview = 0
  let version = 3
  let decides = false
  const writes: unknown[] = []
  const confirmations: unknown[] = []
  const details = () => ({ ...managed, decides, sources: [{ ...source, version }] })
  await page.route(base + '/1?take_over=true', r => r.fulfill({ json: { ...details(), sources_state: String(++preview) } }))
  await page.route(base + '/1', r => {
    if (r.request().method() === 'PUT') {
      writes.push(r.request().postDataJSON())
      if (writes.length === 1) return r.fulfill({ status: 409, json: {} })
      decides = true
    }
    return r.fulfill({ json: details() })
  })
  await page.route(base + '/1/confirm', r => {
    confirmations.push(r.request().postDataJSON())
    version++
    return r.fulfill({ status: 409, json: {} })
  })
  await open(page, '/jobs/1')
  await page.getByRole('button', { name: 'Take over' }).click()
  const dialog = page.getByRole('dialog', { name: 'Take over' })
  await expect(dialog.getByRole('link', { name: '/Sales' })).toHaveAttribute('href', /notebooks\/open/)
  await expect(dialog.getByText(/Runs in progress/)).toBeVisible()
  const take = dialog.getByRole('button', { name: 'Take over' })
  await take.click()
  await expect(dialog.getByText(/changed again/)).toBeVisible()
  expect(writes).toHaveLength(1)
  await take.click()
  await page.getByRole('button', { name: 'Confirm version 3' }).click()
  await expect(page.getByRole('button', { name: 'Confirm version 4' })).toBeVisible()
  expect(confirmations).toEqual([{ task_key: 'load', object_id: '42', version: 3 }])
  expect(writes).toEqual(['1','2'].map(sources_state => ({ take_over: true, state: 'old', set: {}, sources_state })))
})

test('everyone and deletion both need a second action', async ({ page }) => {
  await pretend(page, 'CAN_MANAGE')
  const grants: unknown[] = []
  const deleted: unknown[] = []
  await page.route('**/datawell/1/sharing/group', r => r.fulfill({ json: { values: [{ name: 'all', everyone: true }] } }))
  await page.route('**/api/2.0/permissions/jobs/1', r => {
    if (r.request().method() === 'PATCH') grants.push(r.request().postDataJSON())
    return r.fulfill({ json: { access_control_list: [] } })
  })
  await page.route('**/api/2.2/jobs/delete', r => {
    deleted.push(r.request().postDataJSON())
    return r.fulfill({ json: {} })
  })
  await open(page, '/jobs/1/access')
  await expect(page.getByText(/including rows/)).toBeVisible()
  await page.getByRole('button', { name: 'Share' }).click()
  const share = page.getByRole('dialog', { name: 'Share', exact: true })
  await share.getByLabel('Share with').selectOption('all')
  await share.getByRole('button', { name: 'Share', exact: true }).click()
  const approve = page.getByRole('button', { name: 'Share · Everyone' })
  await expect(approve).toBeVisible()
  expect(grants).toEqual([])
  await approve.click()
  await expect(share.getByRole('status')).not.toBeEmpty()
  expect(grants).toEqual([{ access_control_list: [{ group_name: 'all', permission_level: 'CAN_VIEW' }] }])
  await share.getByRole('button', { name: 'Close' }).click()
  await page.getByRole('tab', { name: 'Settings' }).click()
  await page.getByRole('button', { name: 'Delete' }).click()
  await expect(page.getByText(/deletes its runs/)).toBeVisible()
  expect(deleted).toEqual([])
  await page.getByRole('dialog', { name: 'Delete' }).getByRole('button', { name: 'Delete' }).click()
  await expect(page).toHaveURL('/jobs')
  expect(deleted).toEqual([{ job_id: 1 }])
})

test('new job fits a narrow Hebrew dialog', async ({ page }) => {
  await pretend(page)
  await page.setViewportSize({ width: 360, height: 720 })
  await open(page, '/jobs', 'he', 'dark')
  await page.getByRole('button', { name: 'עבודה חדשה' }).click()
  await expect(page.getByRole('dialog')).toBeVisible()
  await checkPage(page)
})

test('taking over starts again if the job changed since it was opened', async ({ page }) => {
  await pretend(page)
  let now = 'old'
  const writes: unknown[] = []
  await page.route(base + '/1', r => r.fulfill({ json: { ...managed, state: now } }))
  await page.route(base + '/1?take_over=true', r => r.fulfill({ json: { ...managed, state: 'new', sources_state: '1' } }))
  page.on('request', r => { if (r.method() === 'PUT' && r.url().includes('/jobs/')) writes.push(r.url()) })
  await open(page, '/jobs/1')
  await expect(page.getByRole('button', { name: 'Take over' })).toBeVisible()
  now = 'new'
  await page.getByRole('button', { name: 'Take over' }).click()
  await expect(page.getByText(/Someone changed this job/)).toBeVisible()
  await expect(page.getByRole('dialog', { name: 'Take over' })).toHaveCount(0)
  await page.getByRole('button', { name: 'Take over' }).click()
  await expect(page.getByRole('dialog', { name: 'Take over' }).getByText(/Runs in progress/)).toBeVisible()
  expect(writes).toEqual([])
})

test('closing asks before it loses what someone typed, and a step keeps its kind', async ({ page }) => {
  await pretend(page, 'IS_OWNER')
  await page.route(base + '/1', r => r.fulfill({ json: { ...managed, level: 'IS_OWNER', decides: true } }))
  await page.route(base + '/times', r => r.fulfill({ json: { next: [started] } }))
  await open(page, '/jobs/1/steps')
  await page.getByRole('button', { name: 'load', exact: true }).click()
  const form = page.getByRole('dialog', { name: 'Edit step' })
  await expect(form.getByLabel('What to run')).toBeDisabled()
  await form.getByRole('button', { name: 'Close' }).click()
  await expect(form).toHaveCount(0)
  await page.getByRole('button', { name: 'load', exact: true }).click()
  await form.getByLabel('Name', { exact: true }).fill('other')
  await form.getByRole('button', { name: 'Close' }).click()
  await expect(page.getByRole('button', { name: 'Keep editing' })).toBeVisible()
  await page.getByRole('button', { name: 'Keep editing' }).click()
  await expect(form.getByLabel('Name', { exact: true })).toHaveValue('other')
})
