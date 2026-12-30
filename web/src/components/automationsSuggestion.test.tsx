import { describe, expect, it } from 'vitest'
import { de } from '../locales/suggestions/de'
import { en } from '../locales/suggestions/en'
import { suggestionWords } from './automationsSuggestion'

const followUp = {
  pattern: 'followup',
  triggerField: 'Status',
  triggerSet: 'option',
  triggerValue: 'Done',
  field: 'Completed on',
  set: 'today',
  cases: 41,
  total: 44,
  days: 90,
}

describe('suggestionWords', () => {
  it('says what people do, with the numbers', () => {
    expect(suggestionWords(followUp, en)).toEqual({
      title: "When Status becomes “Done”, set Completed on to today's date",
      numbers: '41 of 44 times in the last 90 days.',
    })
    expect(suggestionWords(followUp, de).title).toBe(
      'Wenn Status zu “Done” wird, Completed on auf das heutige Datum setzen',
    )
  })

  it('has words for every pattern', () => {
    for (const pattern of ['default', 'reminder', 'form']) {
      const words = suggestionWords({ ...followUp, pattern, dateField: 'Due' }, en)
      expect(words.title).not.toContain('{')
      expect(words.numbers).not.toContain('{')
    }
  })
})
