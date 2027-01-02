import type { Schemas } from '../api/client'

/** What a level allows, as a message key. */
export const levelNames: Record<Schemas['SecretScope']['level'], string> = { READ: 'share.use', WRITE: 'share.edit', MANAGE: 'share.manage' }

// As the server checks them.
export const scopeName = /^[A-Za-z0-9_.@-]{1,128}$/
export const keyName = /^[A-Za-z0-9_.-]{1,128}$/
export const mostBytes = 128 * 1024

/** Why a value can't be saved, as a message key, or nothing. */
export const valueProblem = (value: string) => {
  const size = new TextEncoder().encode(value).length
  return size === 0 || size > mostBytes ? 'secrets.valueWrong' : ''
}

/** Whether results can't hide it, because it is too short. */
export const tooShort = (value: string) => value !== '' && [...value].length < 4

/** The Python that reads a secret. Names have no character that needs care. */
export const code = (scope: string, key: string) => `dbutils.secrets.get("${scope}", "${key}")`
