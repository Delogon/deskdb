import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useHideSuggestion } from '../lib/api/suggestions'
import { type TableHealth, useBaseHealth, useHealthActions } from '../lib/api/tableHealth'
import { I18nProvider } from '../lib/i18n'
import SuggestionsTab from './SuggestionsTab'
import { TableHealthPanel } from './TableHealthPanel'

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children, params, search: _s, ...rest }: Record<string, unknown>) => (
    <a href="/x" {...(rest as object)}>
      {children as ReactNode}
    </a>
  ),
}))
vi.mock('../lib/api/tableHealth', () => ({
  useBaseHealth: vi.fn(),
  useHealthActions: vi.fn(),
  healthKeys: { base: (id: string) => ['table-health', id] },
}))
vi.mock('../lib/api/suggestions', () => ({ useHideSuggestion: vi.fn() }))
vi.mock('../pages/base/PagesSidebar', () => ({
  useNewPage: () => ({ start, dialog: null }),
}))
vi.mock('./HistoryKeep', () => ({ HistoryKeep: () => null }))
vi.mock('./AutoIndexSwitch', () => ({ AutoIndexSwitch: () => null }))

const hide = vi.fn()
const apply = vi.fn()
const start = vi.fn()

const table = {
  tableId: 't1',
  baseId: 'b1',
  name: 'Tickets',
  rows: 24,
  bytes: 0,
  indexBytes: 0,
  toastBytes: 0,
  totalBytes: 0,
  deadRatio: 0,
  growthPerDay: 0,
  bytesGrowthPerDay: 0,
  inserts: 0,
  updates: 0,
  deletes: 0,
  sizeClass: 'small',
  jobs: [],
  findings: [
    {
      kind: 'links.hierarchy_candidate',
      severity: 'advice',
      suggestion: true,
      dismissed: false,
      fields: [{ id: 'f1', name: 'Parent' }],
      evidence: { links: 12, records: 12 },
      action: { kind: 'set_hierarchy', auto: false },
    },
    {
      kind: 'personal.candidate',
      severity: 'advice',
      suggestion: true,
      dismissed: true,
      snoozedUntil: '2027-01-29T12:00:00Z',
      fields: [{ id: 'f2', name: 'Mobile' }],
      evidence: { kind: 'phone', by: 'type' },
    },
  ],
} as unknown as TableHealth

function ui(node: ReactNode) {
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nProvider>{node}</I18nProvider>
    </QueryClientProvider>,
  )
}

beforeEach(() => {
  hide.mockReset()
  apply.mockReset().mockResolvedValue({})
  vi.mocked(useHideSuggestion).mockReturnValue({ mutate: hide, isPending: false } as never)
  vi.mocked(useHealthActions).mockReturnValue({
    apply: { mutateAsync: apply, isPending: false },
    dismiss: { isPending: false },
    cancel: { isPending: false },
  } as never)
  vi.mocked(useBaseHealth).mockReturnValue({
    data: { tables: [table], jobs: [] },
    isPending: false,
  } as never)
})

describe('suggestions tab', () => {
  it('groups by table, applies, and hides per field', () => {
    ui(<SuggestionsTab baseId="b1" tables={[table]} />)
    expect(screen.getByRole('heading', { name: 'Tickets' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Apply (Tickets, Parent)' }))
    expect(apply).toHaveBeenCalledWith({
      tableId: 't1',
      kind: 'links.hierarchy_candidate',
      fieldIds: ['f1'],
    })
    fireEvent.click(screen.getByRole('button', { name: 'Not now (Tickets, Parent)' }))
    fireEvent.click(screen.getByRole('button', { name: 'Never for this field (Tickets, Parent)' }))
    expect(hide.mock.calls.map((c) => c[0].how)).toEqual(['later', 'never'])
    expect(screen.queryByRole('button', { name: /Mobile/ })).toBeNull()
    fireEvent.click(screen.getByRole('checkbox', { name: 'Show hidden suggestions' }))
    fireEvent.click(screen.getByRole('button', { name: 'Show again (Tickets, Mobile)' }))
    expect(hide).toHaveBeenLastCalledWith(
      { tableId: 't1', kind: 'personal.candidate', fieldIds: ['f2'], how: 'restore' },
      expect.anything(),
    )
    // What a hidden item was about is said: the item itself is gone.
    act(() => hide.mock.lastCall?.[1].onSuccess())
    expect(screen.getByRole('status').textContent).toBe('Shown again: Tickets, Mobile.')
  })

  it('opens "New page" with the template of a page suggestion', async () => {
    const page = {
      ...table,
      findings: [
        {
          kind: 'page.task_tracker',
          severity: 'advice',
          suggestion: true,
          dismissed: false,
          fields: [{ id: 'f3', name: 'Title' }],
          evidence: { template: 'task_tracker', tables: ['Tickets'] },
        },
      ],
    } as unknown as TableHealth
    ui(<SuggestionsTab baseId="b1" tables={[page]} />)
    expect(screen.getByText('A task tracker page fits these tables')).toBeTruthy()
    // It is about the table: no field is named, and "Never" is for the page.
    expect(screen.getByRole('button', { name: 'Never (Tickets)' })).toBeTruthy()
    fireEvent.click(await screen.findByRole('button', { name: 'Apply (Tickets)' }))
    expect(start).toHaveBeenCalledWith('task_tracker')
  })

  it('is a tab of table health, reached with the arrow keys', async () => {
    ui(<TableHealthPanel baseId="b1" canChange />)
    const health = screen.getByRole('tab', { name: 'Health' })
    const suggestions = screen.getByRole('tab', { name: 'Suggestions (1)' })
    expect(health.getAttribute('aria-selected')).toBe('true')
    // The health tab leaves suggestions to their own tab.
    expect(screen.queryByText('Parent')).toBeNull()
    fireEvent.keyDown(health, { key: 'ArrowRight' })
    expect(suggestions.getAttribute('aria-selected')).toBe('true')
    expect(document.activeElement).toBe(suggestions)
    expect(await screen.findByRole('button', { name: 'Apply (Tickets, Parent)' })).toBeTruthy()
  })

  it('has no tab for a person who can act on nothing', () => {
    ui(<TableHealthPanel baseId="b1" canChange={false} />)
    expect(screen.queryByRole('tab')).toBeNull()
  })

  it('lands on the suggestions a link points at, once they have loaded', async () => {
    const scrolled = vi.fn()
    Element.prototype.scrollIntoView = scrolled
    ui(<TableHealthPanel baseId="b1" canChange tab="suggestions" />)
    const tab = screen.getByRole('tab', { name: /^Suggestions/ })
    await waitFor(() => expect(document.activeElement).toBe(tab))
    expect(scrolled).toHaveBeenCalledWith({ block: 'start' })
  })
})
