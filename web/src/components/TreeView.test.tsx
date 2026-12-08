import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import * as generated from '../lib/api/generated'
import { I18nProvider } from '../lib/i18n'
import { TreeView, type TreeViewProps } from './TreeView'
import { CREATED, type Fake, installFake, NAME, NOTE, type Row } from './treeNetworkFixture'

vi.mock('../lib/api/generated', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api/generated')>()
  return {
    ...actual,
    getTable: vi.fn(),
    listTables: vi.fn(),
    queryRecords: vi.fn(),
    traverseBase: vi.fn(),
    updateRecords: vi.fn(),
    getRecord: vi.fn(),
  }
})
vi.mocked(generated)

const columns = [
  { id: NAME.id, name: 'Name', type: 'text', isPrimary: true },
  { id: NOTE.id, name: 'Note', type: 'text' },
]

function mount(extra: Partial<TreeViewProps> = {}) {
  const onOpen = vi.fn()
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const props: TreeViewProps = {
    name: 'Org',
    tableId: 'table-1',
    viewId: 'view-1',
    baseId: 'base-1',
    fields: columns,
    config: undefined,
    locked: false,
    canWrite: true,
    onConfigChange: vi.fn(),
    onOpen,
    ...extra,
  }
  render(
    <QueryClientProvider client={client}>
      <I18nProvider>
        <TreeView {...props} />
      </I18nProvider>
    </QueryClientProvider>,
  )
  return { onOpen, props }
}

const org: Row[] = [
  { id: 'hq', name: 'HQ', note: 'main' },
  { id: 'sales', name: 'Sales', parent: 'hq' },
  { id: 'ops', name: 'Ops', parent: 'hq' },
  { id: 'emea', name: 'EMEA', parent: 'sales' },
  { id: 'berlin', name: 'Berlin', parent: 'emea' },
  { id: 'solo', name: 'Solo' },
]

function row(name: string): HTMLElement {
  const found = screen
    .queryAllByRole('row')
    .find(
      (r) =>
        r.hasAttribute('data-row') &&
        within(r).queryByRole('button', { name: new RegExp(`^${name}$`) }),
    )
  if (!found) throw new Error(`no row ${name}`)
  return found
}

describe('TreeView', () => {
  let fake: Fake
  beforeEach(() => {
    // jsdom has no modal dialogs.
    HTMLDialogElement.prototype.showModal = function showModal() {
      this.setAttribute('open', '')
    }
    HTMLDialogElement.prototype.close = function close() {
      this.removeAttribute('open')
    }
    fake = installFake(org, { refuseLoops: true })
  })

  it('shows the records without a parent and counts what lies below them', async () => {
    mount()
    expect(await screen.findByRole('treegrid', { name: 'Org' })).toBeTruthy()
    await screen.findByText('HQ')
    expect(screen.getByText('Solo')).toBeTruthy()
    expect(screen.queryByText('Sales')).toBeNull()
    // HQ has four records below it, Solo none (so no expander).
    await waitFor(() => expect(within(row('HQ')).getByLabelText('4 records below')).toBeTruthy())
    expect(row('Solo').getAttribute('aria-expanded')).toBeNull()
    expect(row('HQ').getAttribute('aria-expanded')).toBe('false')
    expect(row('HQ').getAttribute('aria-level')).toBe('1')
  })

  it('shows system times formatted, not as raw ISO text', async () => {
    fake = installFake([{ id: 'a', name: 'Alpha', created: '2026-12-08T21:48:56.520818Z' }])
    mount({
      fields: [
        ...columns,
        { id: CREATED.id, name: 'Created', type: 'createdTime', readOnly: true },
      ],
    })
    await screen.findByText('Alpha')
    const cell = await within(row('Alpha')).findByText(/2026/)
    expect(cell.textContent).not.toContain('T21:48')
    expect(cell.textContent).toMatch(/Dec/)
  })

  it('expands on demand, one branch at a time, and folds again', async () => {
    mount()
    await screen.findByText('HQ')
    const before = fake.calls.records
    fireEvent.click(screen.getByRole('button', { name: 'Expand HQ' }))
    await screen.findByText('Sales')
    expect(screen.getByText('Ops')).toBeTruthy()
    expect(screen.queryByText('EMEA')).toBeNull()
    expect(fake.calls.records).toBe(before + 1)
    expect(row('Sales').getAttribute('aria-level')).toBe('2')
    expect(row('HQ').getAttribute('aria-expanded')).toBe('true')
    fireEvent.click(screen.getByRole('button', { name: 'Collapse HQ' }))
    expect(screen.queryByText('Sales')).toBeNull()
  })

  it('is a tree grid for the keyboard: arrows walk and fold, Enter opens', async () => {
    const { onOpen } = mount()
    await screen.findByText('HQ')
    const hq = row('HQ')
    hq.focus()
    fireEvent.keyDown(hq, { key: 'ArrowRight' })
    await screen.findByText('Sales')
    fireEvent.keyDown(hq, { key: 'ArrowRight' })
    await waitFor(() => expect(document.activeElement).toBe(row('Sales')))
    fireEvent.keyDown(row('Sales'), { key: 'ArrowRight' })
    await screen.findByText('EMEA')
    fireEvent.keyDown(row('Sales'), { key: 'ArrowDown' })
    await waitFor(() => expect(document.activeElement).toBe(row('EMEA')))
    // Left on a closed node goes to its parent, Left on an open one folds it.
    fireEvent.keyDown(row('EMEA'), { key: 'ArrowLeft' })
    await waitFor(() => expect(document.activeElement).toBe(row('Sales')))
    fireEvent.keyDown(row('Sales'), { key: 'ArrowLeft' })
    await waitFor(() => expect(screen.queryByText('EMEA')).toBeNull())
    fireEvent.keyDown(row('Sales'), { key: 'Enter' })
    expect(onOpen).toHaveBeenCalledWith('sales')
    // Only the focused row is a tab stop.
    expect(
      screen.getAllByRole('row').filter((r) => r.getAttribute('tabindex') === '0'),
    ).toHaveLength(1)
    fireEvent.keyDown(row('Sales'), { key: 'End' })
    await waitFor(() => expect(document.activeElement).toBe(row('Solo')))
  })

  it('moves a record under another one by drag and drop and shows the new place', async () => {
    mount()
    await screen.findByText('HQ')
    fireEvent.click(screen.getByRole('button', { name: 'Expand HQ' }))
    await screen.findByText('Ops')
    const transfer = { effectAllowed: '', setData: vi.fn() }
    fireEvent.dragStart(row('Solo'), { dataTransfer: transfer })
    fireEvent.dragOver(row('Ops'), { dataTransfer: transfer })
    fireEvent.drop(row('Ops'), { dataTransfer: transfer })
    await waitFor(() => expect(fake.moves).toEqual([['solo', 'ops']]))
    await screen.findByText('Solo now sits under Ops.')
  })

  it("refuses a move that would close a loop, with the server's message", async () => {
    mount()
    await screen.findByText('HQ')
    fireEvent.click(screen.getByRole('button', { name: 'Expand HQ' }))
    await screen.findByText('Sales')
    const transfer = { effectAllowed: '', setData: vi.fn() }
    fireEvent.dragStart(row('HQ'), { dataTransfer: transfer })
    fireEvent.drop(row('Sales'), { dataTransfer: transfer })
    expect((await screen.findByRole('alert')).textContent).toContain('loop')
    expect(fake.moves).toEqual([])
    expect(row('HQ')).toBeTruthy()
  })

  it('moves a record without a pointer: the Move to dialog', async () => {
    mount()
    await screen.findByText('Solo')
    fireEvent.keyDown(row('Solo'), { key: 'm' })
    const dialog = await screen.findByRole('dialog', { hidden: true })
    const finder = within(dialog).getByRole('combobox', { hidden: true })
    fireEvent.change(finder, { target: { value: 'ops' } })
    const option = await within(dialog).findByRole('option', { name: 'Ops', hidden: true })
    fireEvent.keyDown(finder, { key: 'Enter' })
    expect(option).toBeTruthy()
    await waitFor(() => expect(fake.moves).toEqual([['solo', 'ops']]))
  })

  it('shows a record found by search with every branch above it open', async () => {
    mount()
    await screen.findByText('HQ')
    const finder = screen.getByRole('combobox', { name: 'Show a record in the tree' })
    fireEvent.change(finder, { target: { value: 'berlin' } })
    await screen.findByRole('option', { name: 'Berlin' })
    fireEvent.keyDown(finder, { key: 'Enter' })
    await screen.findByText('Berlin')
    expect(row('Berlin').getAttribute('aria-level')).toBe('4')
    await waitFor(() => expect(document.activeElement).toBe(row('Berlin')))
    expect(row('EMEA').getAttribute('aria-expanded')).toBe('true')
  })

  it('does not offer moving to someone who cannot write', async () => {
    mount({ canWrite: false })
    await screen.findByText('HQ')
    expect(row('HQ').getAttribute('draggable')).not.toBe('true')
    expect(screen.queryByRole('button', { name: /Move HQ/ })).toBeNull()
  })

  it('says what to do when the table has no hierarchy field', async () => {
    vi.mocked(generated.getTable).mockImplementation((async () => ({
      data: {
        id: 'table-1',
        baseId: 'base-1',
        name: 'T',
        ordinal: 0,
        createdAt: '',
        fields: [NAME],
        views: [],
      },
      response: { ok: true, status: 200 },
      request: new Request('http://x'),
    })) as never)
    mount()
    expect((await screen.findByText(/marked as a hierarchy/)).textContent).toContain('hierarchy')
  })
})

describe('TreeView with 100,000 records', () => {
  it('reads only the open branches: a few requests, a few rows', async () => {
    // 1,000 top-level records with 99 below each.
    const rows: Row[] = []
    for (let j = 0; j < 1000; j++) {
      rows.push({ id: `r${j}`, name: `Top ${j}` })
      for (let k = 0; k < 99; k++)
        rows.push({ id: `r${j}-${k}`, name: `Leaf ${j}-${k}`, parent: `r${j}` })
    }
    const fake = installFake(rows)
    mount()
    await screen.findByText('Top 0')
    // One page of roots, one count for it.
    expect(fake.calls.records).toBe(1)
    expect(fake.calls.traverse).toBe(1)
    expect(screen.getAllByRole('row').length).toBeLessThanOrEqual(1 + 100 + 1)
    fireEvent.click(screen.getByRole('button', { name: 'Expand Top 0' }))
    await screen.findByText('Leaf 0-0')
    expect(fake.calls.records).toBe(2)
    expect(fake.calls.traverse).toBe(2)
    expect(screen.queryByText('Leaf 1-0')).toBeNull()
    // The roots come a page at a time.
    expect(screen.queryByText('Top 100')).toBeNull()
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Show more' }))
    })
    await screen.findByText('Top 100')
    expect(fake.calls.records).toBe(3)
  })
})
