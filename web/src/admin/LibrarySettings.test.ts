import { createApp, h, type App } from 'vue'
import { afterEach, expect, test, vi } from 'vitest'
import { api } from '../api/client'
import { i18n } from '../i18n'
import LibrarySettings from './LibrarySettings.vue'

const now = {
  ready: true, keepsPasswords: true, signIn: true, url: 'https://mirror.example.com/simple', hosts: [], minAgeDays: 7,
  onlyApproved: false, approved: [], refuseMarked: false, accepted: [], revision: 'r1',
}
/** Lets an answer arrive and the page show it. */
const settle = () => new Promise((resolve) => setTimeout(resolve))
let app: App

async function form(saved: object = now) {
  vi.spyOn(api, 'GET').mockResolvedValue({ data: saved, response: { ok: true, status: 200 } } as never)
  const put = vi.spyOn(api, 'PUT').mockResolvedValue({ response: { ok: true, status: 204 } } as never)
  app = createApp({ render: () => h(LibrarySettings) })
  app.use(i18n).mount(document.body.appendChild(document.createElement('div')))
  await settle()
  async function edit() {
    ;[...document.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Edit settings')!.click()
    await settle()
  }
  await edit()
  async function input(label: string, value: string) {
    const name = [...document.querySelectorAll('label')].find((l) => l.textContent?.trim() === label)!
    const field = document.getElementById(name.htmlFor) as HTMLInputElement
    field.value = value
    field.dispatchEvent(new Event('input'))
    await settle()
  }
  async function save() {
    document.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }))
    await settle()
  }
  return { edit, input, save, put }
}

/** Clears the box that keeps the saved password. */
async function forget() {
  document.querySelector<HTMLInputElement>('input[type=checkbox]')!.click()
  await settle()
}

afterEach(() => {
  app.unmount()
  document.body.innerHTML = ''
  vi.restoreAllMocks()
})

test('the saved password stays with its address only', async () => {
  const { edit, input, save, put } = await form()
  await input('Address of your own source', 'https://mirror.example.com/simple/')
  expect(document.body.textContent).toContain('Keep the saved user name')
  await save()
  expect(put).toHaveBeenLastCalledWith(expect.anything(), { body: expect.objectContaining({ keepSignIn: true, revision: 'r1' }) })
  await edit()
  await input('Address of your own source', 'https://other.example.com/simple')
  expect(document.body.textContent).not.toContain('Keep the saved user name')
  await save()
  expect(put).toHaveBeenLastCalledWith(expect.anything(), { body: expect.objectContaining({ url: 'https://other.example.com/simple', keepSignIn: false }) })
})

test('a user name needs a password, and going back to PyPI forgets both', async () => {
  const { input, save, put } = await form()
  await forget()
  await input('User name', 'ada')
  await save()
  expect(put).not.toHaveBeenCalled()
  expect(document.body.textContent).toContain('Enter both the user name and the password')
  await input('Address of your own source', '')
  await input('Minimum age of a version, in days', '14')
  await save()
  const { body } = put.mock.calls[0]![1] as unknown as { body: Record<string, unknown> }
  expect(body).toMatchObject({ url: '', minAgeDays: 14, keepSignIn: false })
  expect(body).not.toHaveProperty('username')
})

test('what was typed for one address never goes to another', async () => {
  const { input, save, put } = await form({ ...now, signIn: false })
  await input('User name', 'ada')
  await input('Password', 'secret')
  await input('Address of your own source', 'https://other.example.com/simple')
  await save()
  const { body } = put.mock.calls[0]![1] as unknown as { body: Record<string, unknown> }
  expect(body).toMatchObject({ url: 'https://other.example.com/simple', keepSignIn: false })
  expect(body).not.toHaveProperty('password')
})

test('the password can go while the address stays, and a slash is no address', async () => {
  const { edit, input, save, put } = await form()
  await forget()
  await save()
  expect(put).toHaveBeenLastCalledWith(expect.anything(), { body: expect.objectContaining({ url: now.url, keepSignIn: false }) })
  await edit()
  await input('Address of your own source', '/')
  await save()
  expect(put).toHaveBeenLastCalledWith(expect.anything(), { body: expect.objectContaining({ url: '/' }) })
})
