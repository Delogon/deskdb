import { Grid, type GridColumn, type GridRow, type GridUser } from '@deskdb/grid'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

describe('@deskdb/grid field plugins', () => {
  it('distinguishes a formula evaluation error from a blank read-only cell', () => {
    const { container } = render(
      <Grid
        columns={[{ id: 'formula', name: 'Ratio', type: 'formula', readOnly: true }]}
        rows={[
          {
            id: 'failed',
            values: {},
            evaluationErrors: { formula: { message: 'Division by zero.' } },
          },
          { id: 'blank', values: {} },
        ]}
        initialRect={{ width: 900, height: 300 }}
      />,
    )
    expect(screen.getByText('Division by zero.').closest('td')?.getAttribute('aria-invalid')).toBe(
      'true',
    )
    const blank = container.querySelector('[data-grid-cell="1:0"]')
    expect(blank?.getAttribute('aria-invalid')).toBeNull()
    expect(blank?.textContent?.trim()).toBe('—')
  })

  it('renders lookup results using their target type without enabling edits', () => {
    const onCommitCell = vi.fn()
    const columns: GridColumn[] = [
      {
        id: 'flag',
        name: 'Flag lookup',
        type: 'lookup',
        readOnly: true,
        options: { mode: 'first', targetType: 'checkbox', targetOptions: {} },
      },
      {
        id: 'choice',
        name: 'Choice lookup',
        type: 'lookup',
        readOnly: true,
        options: {
          mode: 'last',
          targetType: 'singleSelect',
          targetOptions: { options: [{ id: 'a', name: 'Active' }] },
        },
      },
    ]
    render(
      <Grid
        columns={columns}
        rows={[{ id: 'r1', values: { flag: true, choice: 'a' } }]}
        onCommitCell={onCommitCell}
        initialRect={{ width: 900, height: 300 }}
      />,
    )
    const checkbox = screen.getByRole('checkbox', { name: 'Flag lookup' }) as HTMLInputElement
    expect(checkbox.checked).toBe(true)
    expect(checkbox.disabled).toBe(true)
    expect(screen.getByText('Active')).toBeTruthy()
    fireEvent.click(checkbox)
    expect(onCommitCell).not.toHaveBeenCalled()
  })
  it('renders clickable tel:, mailto:, and safe https: links while blocking unsafe url schemes', () => {
    const columns: GridColumn[] = [
      { id: 'phone', name: 'Phone', type: 'phone', width: 180 },
      { id: 'email', name: 'Email', type: 'email', width: 200 },
      { id: 'website', name: 'Website', type: 'url', width: 240 },
    ]
    const rows: GridRow[] = [
      {
        id: 'r1',
        values: {
          phone: '+1 (555) 234-5678',
          email: 'ada@example.com',
          website: 'https://example.com/docs',
        },
      },
      {
        id: 'r2',
        values: {
          phone: '',
          email: '',
          website: 'javascript:alert(1)',
        },
      },
    ]

    render(<Grid columns={columns} rows={rows} initialRect={{ width: 900, height: 400 }} />)

    const phoneLink = screen.getByRole('link', { name: '+1 (555) 234-5678' })
    expect(phoneLink.getAttribute('href')).toBe('tel:+15552345678')

    const emailLink = screen.getByRole('link', { name: 'ada@example.com' })
    expect(emailLink.getAttribute('href')).toBe('mailto:ada@example.com')

    const urlLink = screen.getByRole('link', { name: 'https://example.com/docs' })
    expect(urlLink.getAttribute('href')).toBe('https://example.com/docs')
    expect(urlLink.getAttribute('target')).toBe('_blank')

    const unsafeText = screen.getByText('javascript:alert(1)')
    expect(unsafeText.tagName).toBe('SPAN')
    expect(unsafeText.closest('a')).toBeNull()
  })

  it('supports rating button clicks, toggle-to-clear, and keyboard digit shortcuts', () => {
    const columns: GridColumn[] = [
      { id: 'score', name: 'Score', type: 'rating', options: { max: 5 }, width: 180 },
    ]
    const onCommitCell = vi.fn()

    const { container, rerender } = render(
      <Grid
        columns={columns}
        rows={[{ id: 'r1', values: { score: null } }]}
        onCommitCell={onCommitCell}
        initialRect={{ width: 600, height: 300 }}
      />,
    )

    const cell = container.querySelector<HTMLElement>('[data-grid-cell="0:0"]')
    expect(cell).not.toBeNull()
    if (!cell) return

    const buttons = within(cell).getAllByRole('button')
    expect(buttons).toHaveLength(5)

    // Clicking star 4 commits 4.
    const star4 = within(cell).getByRole('button', { name: 'Rate 4 of 5' })
    fireEvent.click(star4)
    expect(onCommitCell).toHaveBeenCalledWith('r1', 'score', 4)

    // Clicking active star 4 clears to null.
    onCommitCell.mockClear()
    rerender(
      <Grid
        columns={columns}
        rows={[{ id: 'r1', values: { score: 4 } }]}
        onCommitCell={onCommitCell}
        initialRect={{ width: 600, height: 300 }}
      />,
    )
    const activeStar4 = within(cell).getByRole('button', { name: 'Rate 4 of 5' })
    expect(activeStar4.getAttribute('aria-pressed')).toBe('true')
    fireEvent.click(activeStar4)
    expect(onCommitCell).toHaveBeenCalledWith('r1', 'score', null)

    // Keyboard '3' commits 3 and '0' commits null.
    onCommitCell.mockClear()
    fireEvent.click(cell)
    fireEvent.keyDown(cell, { key: '3' })
    expect(onCommitCell).toHaveBeenCalledWith('r1', 'score', 3)

    onCommitCell.mockClear()
    fireEvent.keyDown(cell, { key: '0' })
    expect(onCommitCell).toHaveBeenCalledWith('r1', 'score', null)
  })

  it('resolves collaborator, createdBy, and lastModifiedBy users and opens picker only for collaborator', () => {
    const users: GridUser[] = [
      { id: 'u1', name: 'Ada Lovelace', email: 'ada@example.com' },
      { id: 'u2', name: 'Grace Hopper', email: 'grace@example.com' },
    ]
    const columns: GridColumn[] = [
      { id: 'owner', name: 'Owner', type: 'collaborator', width: 200 },
      { id: 'createdBy', name: 'Created By', type: 'createdBy', readOnly: true, width: 200 },
      {
        id: 'updatedBy',
        name: 'Updated By',
        type: 'lastModifiedBy',
        readOnly: true,
        width: 200,
      },
    ]
    const rows: GridRow[] = [
      {
        id: 'r1',
        values: {
          owner: 'u1',
          createdBy: 'u2',
          updatedBy: 'u1',
        },
      },
    ]
    const onCommitCell = vi.fn()

    const { container } = render(
      <Grid
        columns={columns}
        rows={rows}
        users={users}
        onCommitCell={onCommitCell}
        initialRect={{ width: 900, height: 300 }}
      />,
    )

    const ownerCell = container.querySelector<HTMLElement>('[data-grid-cell="0:0"]')
    const createdByCell = container.querySelector<HTMLElement>('[data-grid-cell="0:1"]')
    const updatedByCell = container.querySelector<HTMLElement>('[data-grid-cell="0:2"]')
    expect(ownerCell).not.toBeNull()
    expect(createdByCell).not.toBeNull()
    expect(updatedByCell).not.toBeNull()
    if (!ownerCell || !createdByCell || !updatedByCell) return

    // Resolves user names and initials from users prop.
    expect(ownerCell.textContent).toContain('AL')
    expect(ownerCell.textContent).toContain('Ada Lovelace')
    expect(createdByCell.textContent).toContain('GH')
    expect(createdByCell.textContent).toContain('Grace Hopper')
    expect(updatedByCell.textContent).toContain('AL')
    expect(updatedByCell.textContent).toContain('Ada Lovelace')

    // createdBy and lastModifiedBy are read-only and ignore edit triggers.
    fireEvent.doubleClick(createdByCell)
    fireEvent.keyDown(createdByCell, { key: 'Enter' })
    fireEvent.doubleClick(updatedByCell)
    fireEvent.keyDown(updatedByCell, { key: 'Enter' })
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(onCommitCell).not.toHaveBeenCalled()

    // Double-clicking collaborator opens the picker and selecting a user commits their ID.
    fireEvent.doubleClick(ownerCell)
    const dialog = screen.getByRole('dialog', { name: 'Select Owner' })
    fireEvent.click(within(dialog).getByRole('button', { name: /Grace Hopper/ }))
    expect(onCommitCell).toHaveBeenCalledWith('r1', 'owner', 'u2')
  })

  it('renders stripped plain text preview for longText with richText: true', () => {
    const columns: GridColumn[] = [
      {
        id: 'notes',
        name: 'Notes',
        type: 'longText',
        options: { richText: true },
        width: 280,
      },
    ]
    const rows: GridRow[] = [
      {
        id: 'r1',
        values: {
          notes: '<p>Hello <strong>world</strong> &amp; <em>friends</em></p><p>Line two</p>',
        },
      },
    ]

    const { container } = render(
      <Grid columns={columns} rows={rows} initialRect={{ width: 600, height: 300 }} />,
    )

    const cell = container.querySelector<HTMLElement>('[data-grid-cell="0:0"]')
    expect(cell).not.toBeNull()
    if (!cell) return

    expect(cell.textContent).toBe('Hello world & friends Line two')
    expect(cell.querySelector('p, strong, em')).toBeNull()
  })

  it('opens multiSelect checklist popover on double-click and commits toggled options on Done', () => {
    const columns: GridColumn[] = [
      {
        id: 'tags',
        name: 'Tags',
        type: 'multiSelect',
        width: 240,
        options: {
          options: [
            { id: 'opt-bug', name: 'Bug', color: '#e11d48' },
            { id: 'opt-feat', name: 'Feature', color: '#2563eb' },
            { id: 'opt-docs', name: 'Docs', color: '#16a34a' },
          ],
        },
      },
    ]
    const rows: GridRow[] = [
      {
        id: 'r1',
        values: {
          tags: ['opt-bug'],
        },
      },
    ]
    const onCommitCell = vi.fn()

    const { container } = render(
      <Grid
        columns={columns}
        rows={rows}
        onCommitCell={onCommitCell}
        initialRect={{ width: 600, height: 300 }}
      />,
    )

    const cell = container.querySelector<HTMLElement>('[data-grid-cell="0:0"]')
    expect(cell).not.toBeNull()
    if (!cell) return

    fireEvent.doubleClick(cell)
    const dialog = screen.getByRole('dialog', { name: 'Select Tags' })

    const featureCheckbox = within(dialog).getByLabelText('Feature') as HTMLInputElement
    const docsCheckbox = within(dialog).getByLabelText('Docs') as HTMLInputElement
    expect(featureCheckbox.checked).toBe(false)

    fireEvent.click(featureCheckbox)
    fireEvent.click(docsCheckbox)
    fireEvent.click(within(dialog).getByRole('button', { name: 'Done' }))

    expect(onCommitCell).toHaveBeenCalledWith('r1', 'tags', ['opt-bug', 'opt-feat', 'opt-docs'])
  })
  it.each(['singleSelect', 'multiSelect'])(
    'creates an option while editing %s and stores its server id',
    async (type) => {
      const columns: GridColumn[] = [
        {
          id: 'choice',
          name: 'Choice',
          type,
          options: { options: [{ id: 'existing', name: 'Existing' }] },
        },
      ]
      const multi = type === 'multiSelect'
      const rows = [{ id: 'r1', values: { choice: multi ? ['existing'] : 'existing' } }]
      const onCommitCell = vi.fn()
      const onCreateSelectOption = vi.fn(async () => ({ id: 'new-id', name: 'New option' }))
      const { container } = render(
        <Grid
          columns={columns}
          rows={rows}
          onCommitCell={onCommitCell}
          onCreateSelectOption={onCreateSelectOption}
          initialRect={{ width: 600, height: 300 }}
        />,
      )
      const cell = container.querySelector('[data-grid-cell="0:0"]')
      if (!cell) throw new Error('Expected editable cell')

      fireEvent.doubleClick(cell)
      const dialog = within(screen.getByRole('dialog', { name: 'Select Choice' }))
      const search = dialog.getByLabelText('Filter Choice')
      fireEvent.change(search, { target: { value: '  New option  ' } })
      fireEvent.keyDown(search, { key: 'Enter' })

      if (multi) {
        expect(
          await dialog.findByRole('checkbox', { name: 'New option', checked: true }),
        ).toBeTruthy()
        fireEvent.click(dialog.getByRole('button', { name: 'Done' }))
      }
      await waitFor(() =>
        expect(onCommitCell).toHaveBeenCalledWith(
          'r1',
          'choice',
          multi ? ['existing', 'new-id'] : 'new-id',
        ),
      )
      expect(onCreateSelectOption).toHaveBeenCalledOnce()
      expect(onCreateSelectOption).toHaveBeenCalledWith('choice', 'New option')
    },
  )
})
