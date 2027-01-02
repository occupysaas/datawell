import { expect, test } from 'vitest'
import { code, keyName, scopeName, tooShort, valueProblem } from './names'

test('names are those that the server takes', () => {
  for (const name of ['a', 'Sales_1.x-y', 'x'.repeat(128)]) expect(scopeName.test(name) && keyName.test(name)).toBe(true)
  for (const name of ['', 'a b', 'ä', '"', 'x'.repeat(129), 'a\n']) expect(scopeName.test(name) || keyName.test(name)).toBe(false)
  expect(scopeName.test('ada@example.com')).toBe(true)
  expect(keyName.test('ada@example.com')).toBe(false)
})

test('values are counted in bytes, and short ones in characters', () => {
  expect(valueProblem('')).toBeTruthy()
  expect(valueProblem('x'.repeat(128 * 1024))).toBe('')
  expect(valueProblem('ü'.repeat(65 * 1024))).toBeTruthy()
  expect([tooShort(''), tooShort('abc'), tooShort('😀😀😀'), tooShort('abcd')]).toEqual([false, true, true, false])
})

test('the code to read a secret', () => {
  expect(code('sales', 'salt')).toBe('dbutils.secrets.get("sales", "salt")')
})
