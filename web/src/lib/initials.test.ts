import { expect, it } from 'vitest'
import { filenameFrom } from './download'
import { initials } from './initials'

it('takes the first letters of two words, or the first two of one', () => {
  expect(initials('Ada Lovelace')).toBe('AL')
  expect(initials('  grace   brewster   hopper ')).toBe('GB')
  expect(initials('ada@example.com')).toBe('AD')
  expect(initials('Émile Zola')).toBe('ÉZ')
  expect(initials('   ')).toBe('')
})

it('reads the name of a download from its header', () => {
  expect(filenameFrom('attachment; filename="events.csv"', 'x')).toBe('events.csv')
  expect(filenameFrom("attachment; filename*=UTF-8''na%C3%AFve%20file.csv", 'x')).toBe(
    'naïve file.csv',
  )
  expect(filenameFrom(null, 'fallback.json')).toBe('fallback.json')
})
