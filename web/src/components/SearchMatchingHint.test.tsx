import { render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it } from 'vitest'
import type { BaseSearch } from '../lib/api/queries'
import { I18nProvider } from '../lib/i18n'
import { SearchMatchingHint, SearchNotes } from './SearchMatchingHint'

const hint = 'In large tables, search finds whole words and word beginnings.'

beforeEach(() => window.localStorage.clear())

function wrap(node: React.ReactNode) {
  return <I18nProvider>{node}</I18nProvider>
}

describe('SearchMatchingHint', () => {
  it('says once that large tables are searched by words', () => {
    const { unmount } = render(wrap(<SearchMatchingHint matching="words" />))
    expect(screen.getByText(hint)).toBeTruthy()
    unmount()
    render(wrap(<SearchMatchingHint matching="words" />))
    expect(screen.queryByText(hint)).toBeNull()
  })

  it('says nothing for a search of any part of a word', () => {
    render(wrap(<SearchMatchingHint matching="substrings" />))
    expect(screen.queryByText(hint)).toBeNull()
  })
})

describe('SearchNotes', () => {
  it('names the tables that were not searched, and why', () => {
    const search = {
      matching: undefined,
      notSearched: [
        { tableId: 'a', tableName: 'Orders', reason: 'index_building' },
        { tableId: 'b', tableName: 'Events', reason: 'no_index' },
      ],
    } as unknown as BaseSearch
    render(wrap(<SearchNotes search={search} />))
    expect(screen.getByText('Not searched: Orders, its search index is being built.')).toBeTruthy()
    expect(screen.getByText('Not searched: Events, it has no search index yet.')).toBeTruthy()
  })
})
