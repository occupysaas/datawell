import { expect, test } from 'vitest'
import { fileName, toCsv } from './csv'

const line = (...row: (string | null)[]) => toCsv([], [row]).split('\r\n').slice(1).join('\r\n')

test('a file has a header and one line for each row', () => {
  expect(toCsv(['id', 'na,me'], [['1', 'Ada'], ['2', 'עברית 日本']])).toBe('id,"na,me"\r\n1,Ada\r\n2,עברית 日本\r\n')
  expect(toCsv(['id'], [])).toBe('id\r\n')
})
test('quotes, commas and line breaks stay inside their field', () => {
  expect(line('a"b', 'a,b', 'a\nb', 'a\r\nb')).toBe('"a""b","a,b","a\nb","a\r\nb"\r\n')
})
test('an empty text differs from a missing one', () => expect(line('', null, 'NULL')).toBe('"",,NULL\r\n'))
test('text that a spreadsheet would run gets a quote in front, but numbers stay', () => {
  expect(line('=1+1', '+a', '-a', '@a', '\tx', '-1+1', '＝1')).toBe("'=1+1,'+a,'-a,'@a,\"'\tx\",'-1+1,'＝1\r\n")
  expect(line('-1', '+1.5', '-1.5E-10', '-.5', '1=1', '-')).toBe("-1,+1.5,-1.5E-10,-.5,1=1,'-\r\n")
  expect(line('=HYPERLINK("a","b")')).toBe(`"'=HYPERLINK(""a"",""b"")"\r\n`)
  expect(toCsv(['=cmd'], [])).toBe("'=cmd\r\n")
})
test('a spreadsheet that splits at semicolons gets no formula either', () => {
  expect(line('a;=1+1', 'a;-1', 'a\t@x;+y', 'a; b', 'a\r\n=1+1\n-2')).toBe(`"a;'=1+1","a;-1","a\t'@x;'+y","a; b","a\r\n'=1+1\n-2"\r\n`)
})
test('a very long text takes no time', () => {
  // With a pattern that tries all ways to split the digits, this would run for minutes.
  expect(line(`+${'1'.repeat(1_000_000)}x`)).toHaveLength(1_000_005)
})
test('the name of the file fits every system', () => {
  expect(fileName('Sales: a/b?')).toBe('Sales a b.csv')
  expect(fileName('../..')).toBe('result.csv')
  expect(fileName('\u202egpj.exe')).toBe('gpj.exe.csv')
  expect(fileName('')).toBe('result.csv')
  expect(fileName('מכירות')).toBe('מכירות.csv')
})
