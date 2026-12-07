import { fireEvent, render, screen, within } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import type { BaseSearch } from '../lib/api/queries'
import { I18nProvider } from '../lib/i18n'
import { CommandPalette, type PaletteCommand } from './CommandPalette'

const navigate = vi.fn()
vi.mock('@tanstack/react-router', () => ({ useNavigate: () => navigate }))

const commands: PaletteCommand[] = [
  { id: 'table:t1', label: 'Leads', group: 'Tables', onSelect: vi.fn() },
  { id: 'table:t2', label: 'Acme deals', group: 'Tables', onSelect: vi.fn() },
]

const hits: BaseSearch['hits'] = [
  { kind: 'table', id: 't9', name: 'Acme contacts', tableId: 't9', tableName: 'Acme contacts' },
  { kind: 'record', id: 'r1', name: 'Acme renewal', tableId: 't1', tableName: 'Leads' },
]

function baseSearch(overrides: Partial<BaseSearch> = {}): BaseSearch {
  return {
    baseId: 'b1',
    term: 'acme',
    hits,
    pending: false,
    loadingMore: false,
    failed: false,
    hasMore: false,
    notSearched: [],
    loadMore: vi.fn(),
    retry: vi.fn(),
    ...overrides,
  }
}

function renderPalette(search?: BaseSearch) {
  const onClose = vi.fn()
  const onQueryChange = vi.fn()
  render(
    <I18nProvider>
      <CommandPalette
        open
        onClose={onClose}
        commands={commands}
        search={search}
        onQueryChange={onQueryChange}
      />
    </I18nProvider>,
  )
  const dialog = screen.getByRole('dialog')
  return { dialog, onClose, onQueryChange, input: within(dialog).getByRole('searchbox') }
}

const labels = (dialog: HTMLElement) =>
  within(dialog)
    .queryAllByRole('button')
    .map((button) => button.textContent)

const activeLabel = (dialog: HTMLElement) =>
  dialog.querySelector('[aria-current="true"]')?.textContent

describe('CommandPalette', () => {
  beforeAll(() => {
    if (typeof HTMLDialogElement !== 'undefined') {
      HTMLDialogElement.prototype.showModal = function showModal(this: HTMLDialogElement) {
        this.setAttribute('open', '')
      }
      HTMLDialogElement.prototype.close = function close(this: HTMLDialogElement) {
        this.removeAttribute('open')
        this.dispatchEvent(new Event('close'))
      }
    }
  })

  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    navigate.mockReset()
  })

  it('lists the commands alone while nothing is typed', () => {
    const { dialog } = renderPalette(baseSearch())
    expect(labels(dialog)).toEqual(['Leads Tables', 'Acme deals Tables'])
    expect(within(dialog).queryByText('In this base')).toBeNull()
  })

  it('shows what the base holds for the text before the commands that match it', () => {
    const { dialog, input, onQueryChange } = renderPalette(baseSearch())
    fireEvent.change(input, { target: { value: 'acme' } })
    expect(onQueryChange).toHaveBeenLastCalledWith('acme')
    expect(labels(dialog)).toEqual([
      'Acme contacts Table',
      'Acme renewal Record · Leads',
      'Acme deals Tables',
    ])
    expect(within(dialog).getByText('In this base')).toBeTruthy()
    expect(within(dialog).getByText('Commands')).toBeTruthy()
  })

  it('opens the row the keyboard is on where it leads', () => {
    const { dialog, input, onClose } = renderPalette(baseSearch())
    fireEvent.change(input, { target: { value: 'acme' } })
    expect(activeLabel(dialog)).toBe('Acme contacts Table')
    fireEvent.keyDown(input, { key: 'ArrowDown' })
    expect(activeLabel(dialog)).toBe('Acme renewal Record · Leads')
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(navigate).toHaveBeenCalledWith({
      to: '/bases/$baseId/tables/$tableId',
      params: { baseId: 'b1', tableId: 't1' },
      search: { record: 'r1' },
    })
    expect(onClose).toHaveBeenCalled()
  })

  it('moves through every row with the arrows, wrapping at both ends', () => {
    const { dialog, input } = renderPalette(baseSearch({ hasMore: true }))
    fireEvent.change(input, { target: { value: 'acme' } })
    const rows = [
      'Acme contacts Table',
      'Acme renewal Record · Leads',
      'Show more results',
      'Acme deals Tables',
    ]
    for (const row of rows.slice(1)) {
      fireEvent.keyDown(input, { key: 'ArrowDown' })
      expect(activeLabel(dialog)).toBe(row)
    }
    fireEvent.keyDown(input, { key: 'ArrowDown' })
    expect(activeLabel(dialog)).toBe(rows[0])
    fireEvent.keyDown(input, { key: 'ArrowUp' })
    expect(activeLabel(dialog)).toBe(rows[3])
  })

  it('says so when nothing in the base and no command matches', () => {
    const { dialog, input } = renderPalette(baseSearch({ hits: [] }))
    fireEvent.change(input, { target: { value: 'zzz' } })
    expect(within(dialog).getByText('Nothing in this base matches.')).toBeTruthy()
    expect(within(dialog).getByText('No matching commands.')).toBeTruthy()
    expect(labels(dialog)).toEqual([])
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(navigate).not.toHaveBeenCalled()
  })

  it('asks for the next page from the keyboard', () => {
    const loadMore = vi.fn()
    const { input } = renderPalette(baseSearch({ hasMore: true, loadMore }))
    fireEvent.change(input, { target: { value: 'acme' } })
    fireEvent.keyDown(input, { key: 'ArrowDown' })
    fireEvent.keyDown(input, { key: 'ArrowDown' })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(loadMore).toHaveBeenCalledTimes(1)
    expect(navigate).not.toHaveBeenCalled()
  })

  it('waits while the next page is on its way', () => {
    const { dialog, input } = renderPalette(baseSearch({ hasMore: true, loadingMore: true }))
    fireEvent.change(input, { target: { value: 'acme' } })
    const more = within(dialog).getByRole('button', { name: 'Loading…' })
    expect(more.hasAttribute('disabled')).toBe(true)
  })

  it('offers another try when the search failed', () => {
    const retry = vi.fn()
    const { dialog, input } = renderPalette(baseSearch({ failed: true, hits: [], retry }))
    fireEvent.change(input, { target: { value: 'acme' } })
    expect(within(dialog).getByText('The search failed.')).toBeTruthy()
    expect(labels(dialog)).toEqual(['Retry', 'Acme deals Tables'])
    fireEvent.click(within(dialog).getByRole('button', { name: 'Retry' }))
    expect(retry).toHaveBeenCalledTimes(1)
  })

  it('closes on Escape at once, instead of only clearing the text', () => {
    const { dialog, input, onClose } = renderPalette(baseSearch())
    fireEvent.change(input, { target: { value: 'acme' } })
    fireEvent.keyDown(input, { key: 'Escape' })
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(dialog.hasAttribute('open')).toBe(false)
  })

  it('keeps the commands usable while the base is still being searched', () => {
    const { dialog, input } = renderPalette(baseSearch({ pending: true }))
    fireEvent.change(input, { target: { value: 'acme' } })
    expect(within(dialog).getByText('Searching…')).toBeTruthy()
    expect(labels(dialog)).toEqual(['Acme deals Tables'])
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(navigate).not.toHaveBeenCalled()
    expect(commands[1]?.onSelect).toHaveBeenCalled()
  })

  // M7-D16
  it('offers the search by meaning only where the base has it, and marks why a record was found', () => {
    const onMode = vi.fn()
    const search = baseSearch({
      hits: [
        {
          kind: 'record',
          id: 'r2',
          name: 'Printer jam',
          tableId: 't1',
          tableName: 'Tickets',
          matchedBy: 'both',
          matchedField: 'Description',
        },
      ],
      notice: 'provider',
    })
    const { rerender } = render(
      <I18nProvider>
        <CommandPalette open onClose={vi.fn()} commands={commands} search={search} />
      </I18nProvider>,
    )
    expect(screen.queryByRole('radio')).toBeNull()
    rerender(
      <I18nProvider>
        <CommandPalette
          open
          onClose={vi.fn()}
          commands={commands}
          search={search}
          searchModes={['text', 'meaning', 'hybrid']}
          searchMode="hybrid"
          onSearchModeChange={onMode}
        />
      </I18nProvider>,
    )
    const dialog = screen.getByRole('dialog')
    fireEvent.change(within(dialog).getByRole('searchbox'), { target: { value: 'printer' } })
    expect(within(dialog).getAllByRole('radio')).toHaveLength(3)
    fireEvent.click(within(dialog).getByLabelText('By meaning'))
    expect(onMode).toHaveBeenCalledWith('meaning')
    expect(within(dialog).getByText(/text and meaning \(Description\)/)).toBeTruthy()
    expect(within(dialog).getByText(/did not answer, so these are text results/)).toBeTruthy()
  })
})
