import {
  Grid,
  type GridColumn,
  type GridRow,
  type LinkRecord,
  type LinkRecordPage,
} from '@deskdb/grid'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

const name: GridColumn = { id: 'name', name: 'Name', type: 'text', isPrimary: true }
const people: GridColumn = {
  id: 'people',
  name: 'People',
  type: 'link',
  link: {
    targetTableId: 'table-people',
    relation: 'manyToMany',
    deleteBehavior: 'clearReference',
    selfLink: false,
  },
}
const rows: GridRow[] = [
  { id: 'r1', values: { name: 'Alpha', people: ['p1', 'p2', 'p9'] } },
  { id: 'r2', values: { name: 'Beta' } },
]
const ada: LinkRecord = { id: 'p1', label: 'Ada' }
const grace: LinkRecord = { id: 'p2', label: 'Grace' }
const linus: LinkRecord = { id: 'p3', label: 'Linus' }
const untitled: LinkRecord = { id: 'p4', label: 'Untitled record' }

function search(...pages: LinkRecordPage[]) {
  return vi.fn(async (_columnId: string, query: string): Promise<LinkRecordPage> => {
    const all = pages[0]?.records ?? []
    const records = query ? all.filter((r) => r.label.includes(query)) : all
    return { records, more: Boolean(pages[0]?.more && !query) }
  })
}

function cell(container: HTMLElement, position: string) {
  const element = container.querySelector<HTMLElement>(`[data-grid-cell="${position}"]`)
  expect(element).not.toBeNull()
  return element as HTMLElement
}

describe('@deskdb/grid link cells', () => {
  it('renders linked records by label, by id when unknown, and waits while labels load', () => {
    const labeled = render(
      <Grid
        columns={[name, { ...people, linkLabels: { p1: 'Ada', p2: 'Untitled record' } }]}
        rows={rows}
        initialRect={{ width: 900, height: 400 }}
      />,
    )
    const first = cell(labeled.container, '0:1')
    expect(within(first).getByText('Ada')).toBeTruthy()
    expect(within(first).getByText('Untitled record')).toBeTruthy()
    expect(within(first).getByText('p9')).toBeTruthy()
    labeled.unmount()

    const { container } = render(
      <Grid columns={[name, people]} rows={rows} initialRect={{ width: 900, height: 400 }} />,
    )
    expect(within(cell(container, '0:1')).getAllByText('…')).toHaveLength(3)
    expect(within(cell(container, '1:1')).queryByText('…')).toBeNull()
  })

  it('opens with Enter or a typed key, toggles with the keyboard, and commits the selection in order', async () => {
    const onCommitCell = vi.fn()
    const searchRecords = search({ records: [ada, grace, linus, untitled] })
    const { container } = render(
      <Grid
        columns={[name, { ...people, linkLabels: { p1: 'Ada', p2: 'Grace', p9: 'unknown' } }]}
        rows={rows}
        onCommitCell={onCommitCell}
        searchLinkRecords={searchRecords}
        initialRect={{ width: 900, height: 400 }}
      />,
    )
    const target = cell(container, '1:1')
    fireEvent.click(target)
    fireEvent.keyDown(target, { key: 'Enter' })

    const dialog = await screen.findByRole('dialog', { name: 'Link records for People' })
    const input = within(dialog).getByRole('combobox', { name: 'Search records to link' })
    expect(document.activeElement).toBe(input)
    await waitFor(() => expect(searchRecords).toHaveBeenCalledWith('people', ''))
    const list = within(dialog).getByRole('listbox', { name: 'Link records for People' })
    await waitFor(() => expect(within(list).getAllByRole('option')).toHaveLength(4))
    expect(within(list).getByRole('option', { name: 'Ada' }).getAttribute('aria-selected')).toBe(
      'false',
    )

    // ArrowDown moves, Enter toggles the active record; the input keeps focus.
    fireEvent.keyDown(input, { key: 'ArrowDown' })
    expect(input.getAttribute('aria-activedescendant')).toBe(
      within(list).getByRole('option', { name: 'Grace' }).id,
    )
    fireEvent.keyDown(input, { key: 'Enter' })
    fireEvent.keyDown(input, { key: 'ArrowDown' })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(within(list).getByRole('option', { name: 'Grace' }).getAttribute('aria-selected')).toBe(
      'true',
    )
    expect(within(list).getByRole('option', { name: 'Linus' }).getAttribute('aria-selected')).toBe(
      'true',
    )
    expect(within(dialog).getByRole('button', { name: 'Unlink Grace' })).toBeTruthy()

    // A click on an option toggles it too and leaves focus in the search.
    fireEvent.click(within(list).getByRole('option', { name: 'Linus' }))
    expect(within(list).getByRole('option', { name: 'Linus' }).getAttribute('aria-selected')).toBe(
      'false',
    )

    fireEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    expect(onCommitCell).toHaveBeenCalledWith('r2', 'people', ['p2'])
    expect(screen.queryByRole('dialog')).toBeNull()

    // Typing a character opens the editor with that character as the search.
    onCommitCell.mockClear()
    fireEvent.click(target)
    fireEvent.keyDown(target, { key: 'L' })
    const typed = await screen.findByRole('combobox', { name: 'Search records to link' })
    expect((typed as HTMLInputElement).value).toBe('L')
    await waitFor(() => expect(searchRecords).toHaveBeenLastCalledWith('people', 'L'))
    await waitFor(() =>
      expect(
        within(screen.getByRole('listbox', { name: 'Link records for People' })).getAllByRole(
          'option',
        ),
      ).toHaveLength(1),
    )
    expect(
      within(screen.getByRole('listbox', { name: 'Link records for People' })).getByRole('option', {
        name: 'Linus',
      }),
    ).toBeTruthy()
    fireEvent.keyDown(typed, { key: 'Escape' })
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(onCommitCell).not.toHaveBeenCalled()
  })

  it('unlinks through chips and Unlink all, and writes nothing when nothing changed', async () => {
    const onCommitCell = vi.fn()
    const { container } = render(
      <Grid
        columns={[name, { ...people, linkLabels: { p1: 'Ada', p2: 'Grace', p9: 'x' } }]}
        rows={rows}
        onCommitCell={onCommitCell}
        searchLinkRecords={search({ records: [ada, grace] })}
        initialRect={{ width: 900, height: 400 }}
      />,
    )
    const target = cell(container, '0:1')
    fireEvent.click(target)
    fireEvent.doubleClick(target)
    const dialog = await screen.findByRole('dialog', { name: 'Link records for People' })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Unlink Grace' }))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    expect(onCommitCell).toHaveBeenCalledWith('r1', 'people', ['p1', 'p9'])

    onCommitCell.mockClear()
    fireEvent.doubleClick(target)
    const again = await screen.findByRole('dialog', { name: 'Link records for People' })
    fireEvent.click(within(again).getByRole('button', { name: 'Done' }))
    // The editor hands back the value it read, so the grid sees no change.
    expect(onCommitCell).not.toHaveBeenCalled()

    fireEvent.doubleClick(target)
    const cleared = await screen.findByRole('dialog', { name: 'Link records for People' })
    fireEvent.click(within(cleared).getByRole('button', { name: 'Unlink all' }))
    fireEvent.click(within(cleared).getByRole('button', { name: 'Done' }))
    expect(onCommitCell).toHaveBeenLastCalledWith('r1', 'people', null)
  })

  it('refuses records claimed elsewhere in a one-to-many link and marks this record in a self-link', async () => {
    const onCommitCell = vi.fn()
    const self: GridColumn = {
      ...people,
      name: 'Parent',
      link: {
        targetTableId: 'table-tasks',
        relation: 'oneToMany',
        deleteBehavior: 'blockDelete',
        selfLink: true,
      },
      linkLabels: {},
    }
    const searchRecords = vi.fn(
      async (): Promise<LinkRecordPage> => ({
        records: [
          { id: 'r1', label: 'Alpha' },
          { id: 'r2', label: 'Beta' },
          { id: 'r3', label: 'Gamma', claimedBy: ['r9'] },
        ],
      }),
    )
    const { container } = render(
      <Grid
        columns={[name, self]}
        rows={rows}
        onCommitCell={onCommitCell}
        searchLinkRecords={searchRecords}
        initialRect={{ width: 900, height: 400 }}
      />,
    )
    const target = cell(container, '0:1')
    fireEvent.click(target)
    fireEvent.keyDown(target, { key: 'Enter' })
    const list = await screen.findByRole('listbox', { name: 'Link records for Parent' })
    await waitFor(() => expect(within(list).getAllByRole('option')).toHaveLength(3))
    const claimed = within(list).getByRole('option', { name: 'Gamma' })
    expect(claimed.getAttribute('aria-disabled')).toBe('true')
    expect(within(list).getByText('Already linked in another record')).toBeTruthy()
    const own = within(list).getByRole('option', { name: 'Alpha' })
    expect(within(list).getByText('this record')).toBeTruthy()

    fireEvent.click(claimed)
    fireEvent.click(own)
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Done' }))
    // A record may link to itself; the claimed record was not selected.
    expect(onCommitCell).toHaveBeenCalledWith('r1', 'people', ['p1', 'p2', 'p9', 'r1'])
  })

  it('creates a record inline when nothing matches, and reports a failed creation', async () => {
    const onCommitCell = vi.fn()
    const createLinkRecord = vi.fn(async (_columnId: string, text: string) => {
      if (text === 'Fail') throw new Error('nope')
      return { id: 'new', label: text } satisfies LinkRecord
    })
    const { container } = render(
      <Grid
        columns={[name, people]}
        rows={rows}
        onCommitCell={onCommitCell}
        searchLinkRecords={search({ records: [ada] })}
        createLinkRecord={createLinkRecord}
        initialRect={{ width: 900, height: 400 }}
      />,
    )
    const target = cell(container, '1:1')
    fireEvent.click(target)
    fireEvent.keyDown(target, { key: 'Enter' })
    const input = (await screen.findByRole('combobox', {
      name: 'Search records to link',
    })) as HTMLInputElement
    await waitFor(() =>
      expect(screen.getByRole('listbox').querySelectorAll('[role="option"]')).toHaveLength(1),
    )

    // An existing exact label is not offered for creation.
    fireEvent.change(input, { target: { value: 'Ada' } })
    await waitFor(() => expect(screen.queryByRole('button', { name: /Create/ })).toBeNull())

    fireEvent.change(input, { target: { value: 'Ada' } })
    fireEvent.change(input, { target: { value: 'New Co' } })
    const create = await screen.findByRole('button', { name: 'Create “New Co”' })
    fireEvent.click(create)
    await waitFor(() => expect(createLinkRecord).toHaveBeenCalledWith('people', 'New Co'))
    await waitFor(() =>
      expect(screen.getByRole('option', { name: 'New Co' }).getAttribute('aria-selected')).toBe(
        'true',
      ),
    )
    expect(input.value).toBe('')
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Done' }))
    expect(onCommitCell).toHaveBeenCalledWith('r2', 'people', ['new'])

    // A failed creation keeps the editor open and says so.
    onCommitCell.mockClear()
    fireEvent.doubleClick(target)
    const again = (await screen.findByRole('combobox', {
      name: 'Search records to link',
    })) as HTMLInputElement
    fireEvent.change(again, { target: { value: 'Fail' } })
    fireEvent.click(await screen.findByRole('button', { name: 'Create “Fail”' }))
    expect(await screen.findByRole('alert')).toBeTruthy()
    expect(screen.getByRole('alert').textContent).toBe('The record could not be created.')
    fireEvent.keyDown(again, { key: 'Escape' })
    expect(onCommitCell).not.toHaveBeenCalled()
  })

  it('reports a failed search and an empty result', async () => {
    const failing = vi.fn(async (): Promise<LinkRecordPage> => {
      throw new Error('offline')
    })
    const { container, unmount } = render(
      <Grid
        columns={[name, people]}
        rows={rows}
        onCommitCell={vi.fn()}
        searchLinkRecords={failing}
        initialRect={{ width: 900, height: 400 }}
      />,
    )
    const target = cell(container, '0:0')
    fireEvent.click(target)
    fireEvent.keyDown(target, { key: 'ArrowRight' })
    fireEvent.keyDown(cell(container, '0:1'), { key: 'Enter' })
    expect((await screen.findByRole('alert')).textContent).toBe('The records could not be loaded.')
    unmount()

    const empty = render(
      <Grid
        columns={[name, people]}
        rows={rows}
        onCommitCell={vi.fn()}
        searchLinkRecords={search({ records: [] })}
        initialRect={{ width: 900, height: 400 }}
      />,
    )
    const link = cell(empty.container, '1:1')
    fireEvent.click(link)
    fireEvent.keyDown(link, { key: 'Enter' })
    expect(await screen.findByText('No matching records')).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Create/ })).toBeNull()
  })
})
