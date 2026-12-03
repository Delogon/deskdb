import { defaultLinkEditorLabels } from '@deskdb/grid'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { LinkField } from './LinkField'

const field = {
  id: 'owners',
  name: 'Owners',
  link: { selfLink: false },
  linkLabels: { p1: 'Ada' } as Record<string, string>,
}

describe('LinkField in the record drawer', () => {
  it('names linked records, marks a self-link, and unlinks through a chip', async () => {
    const onSave = vi.fn(async () => {})
    render(
      <LinkField
        field={{ ...field, link: { selfLink: true }, linkLabels: { p1: 'Ada', r1: 'This one' } }}
        recordId="r1"
        value={['p1', 'r1', 'p2']}
        labels={defaultLinkEditorLabels}
        searchLinkRecords={vi.fn(async () => ({ records: [] }))}
        onSave={onSave}
      />,
    )
    const group = screen.getByRole('group', { name: 'Owners' })
    expect(within(group).getByText('Ada')).toBeTruthy()
    expect(within(group).getByText('This one (this record)')).toBeTruthy()
    // A record without a loaded label is named by its id.
    expect(within(group).getByText('p2')).toBeTruthy()
    fireEvent.click(within(group).getByRole('button', { name: 'Unlink Ada' }))
    await waitFor(() => expect(onSave).toHaveBeenCalledWith(['r1', 'p2']))
  })

  it('links through the picker, saves every change at once, and keeps a refused change visible', async () => {
    const onSave = vi.fn(async (value: string[] | null) => {
      if (value?.includes('p3')) throw new Error('The field "Owners" is one to many.')
    })
    const search = vi.fn(async (_columnId: string, query: string) => ({
      records: [
        { id: 'p1', label: 'Ada' },
        { id: 'p3', label: 'Linus' },
      ].filter((record) => record.label.toLowerCase().includes(query.toLowerCase())),
    }))
    render(
      <LinkField
        field={field}
        recordId="r1"
        value={['p1']}
        labels={defaultLinkEditorLabels}
        searchLinkRecords={search}
        onSave={onSave}
      />,
    )
    expect(screen.queryByRole('combobox')).toBeNull()
    const toggle = screen.getByRole('button', { name: 'Link records' })
    fireEvent.click(toggle)
    expect(toggle.getAttribute('aria-expanded')).toBe('true')
    const input = screen.getByRole('combobox', { name: 'Search records to link' })
    await waitFor(() => expect(screen.getAllByRole('option')).toHaveLength(2))
    expect(screen.getByRole('option', { name: 'Ada' }).getAttribute('aria-selected')).toBe('true')

    // Choosing a record saves the whole list at once.
    fireEvent.click(screen.getByRole('option', { name: 'Linus' }))
    await waitFor(() => expect(onSave).toHaveBeenCalledWith(['p1', 'p3']))
    // The server's words stay with the field; the picker stays open.
    expect((await screen.findByRole('alert')).textContent).toBe(
      'The field "Owners" is one to many.',
    )
    expect(screen.getByRole('combobox')).toBeTruthy()

    // Escape closes the picker; the button toggles it; Done closes it too.
    fireEvent.keyDown(input, { key: 'Escape' })
    expect(screen.queryByRole('combobox')).toBeNull()
    fireEvent.click(toggle)
    expect(screen.getByRole('combobox')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(screen.queryByRole('combobox')).toBeNull()

    // Unlinking the last record clears the field.
    fireEvent.click(screen.getByRole('button', { name: 'Unlink Ada' }))
    await waitFor(() => expect(onSave).toHaveBeenLastCalledWith(null))
  })

  it('creates a record inline when allowed, and offers no creation otherwise', async () => {
    const onSave = vi.fn(async () => {})
    const createLinkRecord = vi.fn(async (_columnId: string, text: string) => ({
      id: 'new',
      label: text,
    }))
    const props = {
      field,
      recordId: 'r1',
      labels: defaultLinkEditorLabels,
      searchLinkRecords: vi.fn(async () => ({ records: [] })),
      onSave,
    } as const
    const first = render(<LinkField {...props} value={[]} />)
    fireEvent.click(screen.getByRole('button', { name: 'Link records' }))
    expect(await screen.findByText('No matching records')).toBeTruthy()
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'Grace' } })
    expect(screen.queryByRole('button', { name: 'Create “Grace”' })).toBeNull()
    first.unmount()

    const second = render(<LinkField {...props} value={[]} createLinkRecord={createLinkRecord} />)
    fireEvent.click(screen.getByRole('button', { name: 'Link records' }))
    fireEvent.change(await screen.findByRole('combobox'), { target: { value: 'Grace' } })
    fireEvent.click(await screen.findByRole('button', { name: 'Create “Grace”' }))
    await waitFor(() => expect(onSave).toHaveBeenCalledWith(['new']))
    // Once the saved value arrives, the chip names the record as it came back.
    second.rerender(<LinkField {...props} value={['new']} createLinkRecord={createLinkRecord} />)
    expect(screen.getByRole('button', { name: 'Unlink Grace' })).toBeTruthy()
  })
})
