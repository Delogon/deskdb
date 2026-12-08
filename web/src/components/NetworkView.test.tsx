import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import * as generated from '../lib/api/generated'
import { I18nProvider } from '../lib/i18n'
import { NetworkView, type NetworkViewProps } from './NetworkView'
import { installFake, NAME, NOTE, type Row } from './treeNetworkFixture'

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

function mount(extra: Partial<NetworkViewProps> = {}) {
  const onOpen = vi.fn()
  const onConfigChange = vi.fn()
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const props: NetworkViewProps = {
    name: 'Around',
    tableId: 'table-1',
    viewId: 'view-1',
    baseId: 'base-1',
    fields: columns,
    config: undefined,
    locked: false,
    onConfigChange,
    onOpen,
    onOpenIn: vi.fn(),
    ...extra,
  }
  render(
    <QueryClientProvider client={client}>
      <I18nProvider>
        <NetworkView {...props} />
      </I18nProvider>
    </QueryClientProvider>,
  )
  return { onOpen, onConfigChange, props }
}

const org: Row[] = [
  { id: 'hq', name: 'HQ' },
  { id: 'sales', name: 'Sales', parent: 'hq' },
  { id: 'ops', name: 'Ops', parent: 'hq' },
  { id: 'emea', name: 'EMEA', parent: 'sales' },
  { id: 'berlin', name: 'Berlin', parent: 'emea' },
  { id: 'paris', name: 'Paris', parent: 'emea' },
]

const showList = () => fireEvent.click(screen.getByRole('button', { name: 'Show as list' }))
function item(name: string): HTMLElement {
  const found = screen
    .queryAllByRole('listitem')
    .find((li) => within(li).queryByText(name, { selector: 'span.font-medium' }))
  if (!found) throw new Error(`no record ${name} in the list`)
  return found
}
const shown = (name: string) => waitFor(() => item(name))

describe('NetworkView', () => {
  it('starts from the first records of the view when none is chosen, and says so', async () => {
    const fake = installFake(org)
    mount()
    showList()
    await shown('HQ')
    expect(fake.calls.traverse).toBe(1)
    expect(screen.getAllByRole('heading', { level: 3 })[0]?.textContent).toContain('Start')
  })

  it('says so when the table has no records', async () => {
    installFake([])
    mount()
    expect(await screen.findByText(/no records yet/)).toBeTruthy()
  })

  it('starts from the chosen records and lists them by distance, with their links as text', async () => {
    const fake = installFake(org)
    mount({ config: { startRecordIds: ['emea'], depth: 1 } })
    showList()
    await shown('Berlin')
    expect(fake.calls.traverse).toBe(1)
    const groups = screen.getAllByRole('heading', { level: 3 }).map((h) => h.textContent)
    expect(groups[0]).toContain('Start')
    expect(groups[1]).toContain('1 links away')
    expect(screen.queryByText('HQ')).toBeNull()
    expect(within(item('EMEA')).getByText(/Linked to: Berlin, Paris, Sales/)).toBeTruthy()
    expect(within(item('Berlin')).getByText(/Linked to: EMEA/)).toBeTruthy()
  })

  it("starts from what the view's filter finds when no record is chosen", async () => {
    installFake(org)
    mount({ filter: { operator: 'eq', fieldId: 'parent', value: 'emea' } })
    showList()
    await shown('Berlin')
    expect(screen.getAllByRole('heading', { level: 3 })[0]?.textContent).toContain('Start')
    expect(within(item('Berlin')).getByText(/start/)).toBeTruthy()
  })

  it('brings in the neighbours of a node on request', async () => {
    const fake = installFake(org)
    mount({ config: { startRecordIds: ['emea'], depth: 1 } })
    showList()
    await shown('Berlin')
    expect(screen.queryByText('HQ')).toBeNull()
    fireEvent.click(within(item('Sales')).getByRole('button', { name: /Bring in linked records/ }))
    await shown('HQ')
    expect(fake.calls.traverse).toBe(2)
    // HQ is two links from the start.
    expect(screen.getAllByRole('heading', { level: 3 }).map((h) => h.textContent)).toContain(
      '2 links away (1)',
    )
    expect(screen.getByText(/more records around it/)).toBeTruthy()
  })

  it('opens a record from the list', async () => {
    installFake(org)
    const { onOpen } = mount({ config: { startRecordIds: ['emea'], depth: 1 } })
    showList()
    await shown('Berlin')
    fireEvent.click(within(item('Berlin')).getByRole('button', { name: /Open/ }))
    expect(onOpen).toHaveBeenCalledWith('berlin')
  })

  it('shows the shortest path between two picked records', async () => {
    installFake(org)
    mount({ config: { startRecordIds: ['emea'], depth: 3 } })
    showList()
    await shown('Ops')
    const joinButton = screen.getByRole('button', { name: 'Path between two' }) as HTMLButtonElement
    expect(joinButton.disabled).toBe(true)
    fireEvent.click(within(item('Berlin')).getByRole('checkbox'))
    fireEvent.click(within(item('Ops')).getByRole('checkbox'))
    await waitFor(() => expect(joinButton.disabled).toBe(false))
    fireEvent.click(joinButton)
    expect((await screen.findByText(/^Path: /)).textContent).toBe(
      'Path: Berlin → EMEA → Sales → HQ → Ops',
    )
  })

  it('says so when there is no connection', async () => {
    installFake([...org, { id: 'solo', name: 'Solo' }])
    mount({ config: { startRecordIds: ['emea', 'solo'], depth: 1 } })
    showList()
    await shown('Solo')
    fireEvent.click(within(item('Berlin')).getByRole('checkbox'))
    fireEvent.click(within(item('Solo')).getByRole('checkbox'))
    fireEvent.click(screen.getByRole('button', { name: 'Path between two' }))
    expect(await screen.findByText(/No connection between Berlin and Solo/)).toBeTruthy()
  })

  it('holds at most 500 records and says how to narrow', async () => {
    const rows: Row[] = [{ id: 'hub', name: 'Hub' }]
    for (let i = 0; i < 700; i++) rows.push({ id: `s${i}`, name: `Spoke ${i}`, parent: 'hub' })
    installFake(rows)
    mount({ config: { startRecordIds: ['hub'], depth: 1 } })
    showList()
    await shown('Hub')
    await waitFor(() => expect(screen.getAllByLabelText(/for a path/).length).toBe(500))
    expect((await screen.findByText(/The picture shows 500 records/)).textContent).toContain(
      'Narrow it',
    )
  })

  it('changes the settings of the view, unless it is locked', async () => {
    installFake(org)
    const { onConfigChange } = mount({ config: { startRecordIds: ['emea'] } })
    await screen.findByLabelText('Links away')
    fireEvent.change(screen.getByLabelText('Links away'), { target: { value: '3' } })
    expect(onConfigChange).toHaveBeenCalledWith({ startRecordIds: ['emea'], depth: 3 })
  })

  it('says why no more start records can be added at the limit', async () => {
    installFake(org)
    const ids = Array.from({ length: 20 }, (_, i) => `r${i}`)
    mount({ config: { startRecordIds: ids, depth: 1 } })
    expect(await screen.findByText(/starts from at most 20 records/)).toBeTruthy()
  })

  it('locks the settings with the view', async () => {
    installFake(org)
    mount({ config: { startRecordIds: ['emea'] }, locked: true })
    expect(((await screen.findByLabelText('Links away')) as HTMLSelectElement).disabled).toBe(true)
    expect(screen.queryByRole('combobox', { name: 'Add a start record' })).toBeNull()
  })

  it('draws the network on a canvas that the keyboard can use, and names the focused record', async () => {
    installFake(org)
    const { onOpen } = mount({ config: { startRecordIds: ['emea'], depth: 1 } })
    const canvas = await screen.findByLabelText(/Around: network of 4 records/)
    canvas.focus()
    fireEvent.focus(canvas)
    fireEvent.keyDown(canvas, { key: 'ArrowRight' })
    expect(
      await screen.findByText(
        /^EMEA, Departments, 3 links|^(Berlin|Paris|Sales), Departments, 1 links/,
      ),
    ).toBeTruthy()
    fireEvent.keyDown(canvas, { key: 'Enter' })
    expect(onOpen).toHaveBeenCalled()
    expect(canvas.getAttribute('aria-description')).toContain('Or show the network as a list')
  })
})
