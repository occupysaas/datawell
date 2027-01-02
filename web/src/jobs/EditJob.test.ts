import { createApp, h, nextTick, type App } from 'vue'
import { createPinia } from 'pinia'
import { routerKey, type Router } from 'vue-router'
import { afterEach, expect, test, vi } from 'vitest'
import { api, compatible, type Schemas } from '../api/client'
import { useSessionStore } from '../stores/session'
import { i18n } from '../i18n'
import EditJob from './EditJob.vue'

const first = { task_key: 'first', notebook_task: { notebook_path: '/sales', base_parameters: { month: '2' } }, extra: 'keep' }
const job = {
  job_id: 1, name: 'Sales', decides: false, state: 'read', sources: [],
  settings: {
    name: 'Sales', tasks: [first], parameters: [{ name: 'date', default: 'yesterday' }],
    schedule: { quartz_cron_expression: '0 0 0 ? * MON-FRI', timezone_id: 'UTC', pause_status: 'PAUSED' },
    email_notifications: { on_success: ['a@example.org'], on_failure: ['old@example.org'], extra: 'keep' }, tags: { area: 'east' },
  },
} as unknown as Schemas['JobDetails']

let app: App
const push = vi.fn()
async function mount(props: { job?: Schemas['JobDetails']; step?: string; notebook?: string }) {
  const pinia = createPinia()
  useSessionStore(pinia).user = { emailAddress: 'maker@example.org' } as Schemas['User']
  app = createApp({ render: () => h(EditJob, props) })
  app.provide(routerKey, { push } as unknown as Router).use(pinia).use(i18n).mount(document.body.appendChild(document.createElement('div')))
  await nextTick()
}
function input(label: string) {
  const field = [...document.querySelectorAll('label')].find(l => l.textContent?.startsWith(label))!
  return document.getElementById(field.htmlFor) as HTMLInputElement
}
function fill(label: string, value: string) {
  const field = input(label)
  field.value = value
  field.dispatchEvent(new Event('input'))
}
async function save() {
  document.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }))
  await new Promise(resolve => setTimeout(resolve))
}
afterEach(() => {
  app.unmount()
  document.body.innerHTML = ''
  vi.restoreAllMocks()
})

test('a manager can change failure mail without sending work or confirming, and keeps the draft after conflict', async () => {
  const put = vi.spyOn(api, 'PUT').mockResolvedValue({ response: { status: 409 } } as never)
  await mount({ job })
  expect(document.body.textContent).not.toContain('Add parameter')
  fill('Email on failure','b@example.org')
  await save()
  expect(put).toHaveBeenCalledWith('/datawell/1/jobs/{id}', { params: { path: { id: 1 } }, body: {
    state: 'read', set: { email_notifications: { on_success: ['a@example.org'], on_failure: ['b@example.org'], extra: 'keep' } }, remove: [],
  } })
  expect(input('Email on failure').value).toBe('b@example.org')
  expect(document.body.textContent).toContain('Load again')
  await save()
  expect(put).toHaveBeenCalledTimes(1)
})

test('editing a step retains nested settings and removes the old name', async () => {
  const put = vi.spyOn(api, 'PUT').mockResolvedValue({ response: { status: 409 } } as never)
  await mount({ job: { ...job, decides: true }, step: 'first' })
  fill('Name','renamed')
  await save()
  expect(put).toHaveBeenCalledWith('/datawell/1/jobs/{id}', { params: { path: { id: 1 } }, body: {
    state: 'read', set: { tasks: [{ ...first, task_key: 'renamed' }] }, remove: ['tasks/first'],
  } })
})

test('the notebook shortcut uses the same form and visible failure address', async () => {
  const post = vi.spyOn(compatible,'POST').mockResolvedValue({ data: { job_id: 7 } } as never)
  await mount({ notebook: '/sales' })
  expect(input('Notebook').value).toBe('/sales')
  expect(input('Email on failure').value).toBe('maker@example.org')
  expect(input('Name').value).toBe('sales')
  fill('Name','Sales')
  await save()
  expect(post).toHaveBeenCalledWith('/api/2.2/jobs/create', { body: {
    name: 'Sales', tasks: [{ task_key: 'first', notebook_task: { notebook_path: '/sales' } }],
    email_notifications: { on_failure: ['maker@example.org'] },
    schedule: { timezone_id: expect.any(String), quartz_cron_expression: '0 0 9 * * ?' },
  } })
  expect(push).toHaveBeenCalledWith('/jobs/7')
})
