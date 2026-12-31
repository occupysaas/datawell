import { expect, test } from 'vitest'
import { quoted, readableSize, sparkTime } from './names'

test('a name can hold anything and stays a name', () => {
  expect(quoted(['main', 'my shop', 'a`; DROP TABLE b --'])).toBe('`main`.`my shop`.`a``; DROP TABLE b --`')
})

test('times from Spark are in UTC', () => {
  expect(sparkTime('2026-12-31 05:06:07.123456')).toBe('2026-12-31T05:06:07.123Z')
  expect(sparkTime('2026-12-31 05:06:07')).toBe('2026-12-31T05:06:07Z')
  expect(sparkTime(null)).toBe('')
  expect(sparkTime('soon')).toBe('')
})

test('sizes are readable', () => {
  expect(readableSize(0, 'en')).toBe('0 byte')
  expect(readableSize(999, 'en')).toBe('999 byte')
  expect(readableSize(1000, 'en')).toBe('1 kB')
  expect(readableSize(1_540_000, 'en')).toBe('1.5 MB')
})
