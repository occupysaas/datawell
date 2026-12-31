import { createApp, h, type App } from 'vue'
import { afterEach, expect, test, vi } from 'vitest'
import { compatible } from '../api/client'
import { i18n } from '../i18n'
import DestinationDialog from './DestinationDialog.vue'

const saved = { id: 'd1', name: 'Alarms', type: 'WEBHOOK' as const, addresses: [], signIn: true }
const ok = { data: {}, response: { ok: true, status: 200 } } as never
/** Lets an answer arrive and the page show it. */
const settle = () => new Promise((resolve) => setTimeout(resolve))
let app: App

async function form(destination?: typeof saved) {
  const done = vi.fn()
  app = createApp({ render: () => h(DestinationDialog, { open: true, webhooks: true, destination, onSaved: done }) })
  app.use(i18n).mount(document.body.appendChild(document.createElement('div')))
  await settle()
  async function input(label: string, value: string) {
    const name = [...document.querySelectorAll('label')].find((l) => l.textContent?.trim() === label)!
    const field = document.getElementById(name.htmlFor) as HTMLInputElement
    field.value = value
    field.dispatchEvent(new Event('input'))
    field.dispatchEvent(new Event('change'))
    await settle()
  }
  async function save() {
    document.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }))
    await settle()
  }
  return { input, save, done }
}

afterEach(() => {
  app.unmount()
  document.body.innerHTML = ''
  vi.restoreAllMocks()
})

test('what was typed for one webhook never goes to another', async () => {
  const post = vi.spyOn(compatible, 'POST').mockResolvedValue(ok)
  const { input, save } = await form()
  await input('Name', 'Alarms')
  await input('Type', 'WEBHOOK')
  await input('Webhook address', 'https://a.example.com')
  await input('User name', 'ada')
  await input('Password', 'secret')
  await input('Type', 'SLACK')
  await input('Webhook address', 'https://b.example.com')
  await input('Type', 'WEBHOOK')
  await save()
  expect(post).not.toHaveBeenCalled()
  await input('Webhook address', 'https://b.example.com')
  await save()
  expect(post).toHaveBeenCalledWith(expect.anything(), { body: { display_name: 'Alarms', config: { generic_webhook: { url: 'https://b.example.com' } } } })
})

test('a new name leaves the saved address alone, and a new password needs the address again', async () => {
  const patch = vi.spyOn(compatible, 'PATCH').mockResolvedValue(ok)
  const { input, save, done } = await form(saved)
  await input('Name', 'Night alarms')
  await input('User name', 'ada')
  await input('Password', 'secret')
  await save()
  expect(patch).not.toHaveBeenCalled()
  expect(document.body.textContent).toContain('Enter the address again too.')
  await input('User name', '')
  await input('Password', '')
  await save()
  expect(patch).toHaveBeenCalledWith(expect.anything(), expect.objectContaining({ body: { display_name: 'Night alarms', config: undefined } }))
  expect(done).toHaveBeenCalledOnce()
})
