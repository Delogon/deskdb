import {
  fireEvent,
  render as renderWithWrapper,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../lib/i18n'
import { SELECT_COLORS } from '../lib/selectColors'
import {
  type SelectOptionDraft,
  SelectOptionManager,
  type SelectOptionManagerProps,
} from './SelectOptionManager'

function render(ui: React.ReactElement) {
  return renderWithWrapper(ui, { wrapper: I18nProvider })
}

function ControlledSelectOptionManager({
  initialOptions = [],
  onChangeSpy,
  onMerge,
  merging,
}: {
  initialOptions?: SelectOptionDraft[]
  onChangeSpy?: (next: SelectOptionDraft[]) => void
  onMerge?: SelectOptionManagerProps['onMerge']
  merging?: boolean
}) {
  const [options, setOptions] = useState<SelectOptionDraft[]>(initialOptions)
  return (
    <SelectOptionManager
      options={options}
      onChange={(next) => {
        setOptions(next)
        onChangeSpy?.(next)
      }}
      onMerge={onMerge}
      merging={merging}
    />
  )
}

describe('SelectOptionManager', () => {
  it('supports adding (without submitting parent form), renaming, recoloring, reordering, and deleting options', () => {
    const onFormSubmit = vi.fn((e: React.FormEvent) => e.preventDefault())
    const onChangeSpy = vi.fn()

    render(
      <form onSubmit={onFormSubmit}>
        <ControlledSelectOptionManager onChangeSpy={onChangeSpy} />
      </form>,
    )

    // Pick Blue color for first new option, then add via Enter without submitting outer form
    const newColorBtn = screen.getByRole('button', { name: /New option color/i })
    fireEvent.click(newColorBtn)
    const newPalette = screen.getByRole('group', { name: 'New option color palette' })
    expect(within(newPalette).getAllByRole('button')).toHaveLength(SELECT_COLORS.length)
    fireEvent.click(within(newPalette).getByRole('button', { name: 'Blue' }))

    const addInput = screen.getByLabelText('New option name')
    fireEvent.change(addInput, { target: { value: 'Todo' } })
    fireEvent.keyDown(addInput, { key: 'Enter' })

    expect(onFormSubmit).not.toHaveBeenCalled()
    expect(onChangeSpy).toHaveBeenLastCalledWith([
      { key: 'draft-1', name: 'Todo', color: '#3b6ded' },
    ])

    // Add second option via Add button
    fireEvent.change(addInput, { target: { value: 'Done' } })
    fireEvent.click(screen.getByRole('button', { name: 'Add' }))

    expect(onFormSubmit).not.toHaveBeenCalled()
    expect(onChangeSpy).toHaveBeenLastCalledWith([
      { key: 'draft-1', name: 'Todo', color: '#3b6ded' },
      { key: 'draft-2', name: 'Done', color: '#178740' },
    ])

    // Rename first option
    const firstInput = screen.getByLabelText('Option 1 name') as HTMLInputElement
    fireEvent.change(firstInput, { target: { value: 'Backlog' } })
    expect(onChangeSpy).toHaveBeenLastCalledWith([
      { key: 'draft-1', name: 'Backlog', color: '#3b6ded' },
      { key: 'draft-2', name: 'Done', color: '#178740' },
    ])

    // Recolor second option ("Done") to Amber
    fireEvent.click(screen.getByRole('button', { name: /Change color for Done/i }))
    const rowPalette = screen.getByRole('group', { name: 'Color palette for Done' })
    const amberSwatch = within(rowPalette).getByRole('button', { name: 'Amber' })
    expect(amberSwatch.getAttribute('aria-pressed')).toBe('false')
    fireEvent.click(amberSwatch)
    expect(onChangeSpy).toHaveBeenLastCalledWith([
      { key: 'draft-1', name: 'Backlog', color: '#3b6ded' },
      { key: 'draft-2', name: 'Done', color: '#b36010' },
    ])

    // Reorder via Move Up / Move Down buttons
    const moveBacklogUp = screen.getByRole('button', {
      name: 'Move Backlog up',
    }) as HTMLButtonElement
    expect(moveBacklogUp.disabled).toBe(true)

    fireEvent.click(screen.getByRole('button', { name: 'Move Done up' }))
    expect(onChangeSpy).toHaveBeenLastCalledWith([
      { key: 'draft-2', name: 'Done', color: '#b36010' },
      { key: 'draft-1', name: 'Backlog', color: '#3b6ded' },
    ])

    fireEvent.click(screen.getByRole('button', { name: 'Move Done down' }))
    expect(onChangeSpy).toHaveBeenLastCalledWith([
      { key: 'draft-1', name: 'Backlog', color: '#3b6ded' },
      { key: 'draft-2', name: 'Done', color: '#b36010' },
    ])

    // Delete first option ("Backlog")
    fireEvent.click(screen.getByRole('button', { name: 'Remove Backlog' }))
    expect(onChangeSpy).toHaveBeenLastCalledWith([
      { key: 'draft-2', name: 'Done', color: '#b36010' },
    ])
    expect(onFormSubmit).not.toHaveBeenCalled()
  })

  it('supports drag-and-drop row reordering', () => {
    const onChangeSpy = vi.fn()
    render(
      <ControlledSelectOptionManager
        initialOptions={[
          { key: 'opt-1', id: 'opt-1', name: 'Low', color: '#64748b' },
          { key: 'opt-2', id: 'opt-2', name: 'Medium', color: '#eab308' },
          { key: 'opt-3', id: 'opt-3', name: 'High', color: '#ef4444' },
        ]}
        onChangeSpy={onChangeSpy}
      />,
    )

    const list = screen.getByRole('list', { name: 'Options' })
    const items = within(list).getAllByRole('listitem')
    const dataTransfer = {
      data: {} as Record<string, string>,
      effectAllowed: 'none',
      dropEffect: 'none',
      setData(key: string, val: string) {
        this.data[key] = val
      },
      getData(key: string) {
        return this.data[key] ?? ''
      },
    }

    const [firstItem, , thirdItem] = items
    if (!firstItem || !thirdItem) {
      throw new Error('Expected 3 option list items')
    }

    const handle = firstItem.querySelector('[data-option-drag-handle]')
    if (!handle) throw new Error('Expected drag handle')
    fireEvent.dragStart(handle, { dataTransfer })
    fireEvent.dragOver(thirdItem, { dataTransfer })
    fireEvent.drop(thirdItem, { dataTransfer })

    expect(onChangeSpy).toHaveBeenLastCalledWith([
      { key: 'opt-2', id: 'opt-2', name: 'Medium', color: '#eab308' },
      { key: 'opt-3', id: 'opt-3', name: 'High', color: '#ef4444' },
      { key: 'opt-1', id: 'opt-1', name: 'Low', color: '#64748b' },
    ])
  })

  it('merges selected persisted options into a target option and resets merge state', async () => {
    const onMerge = vi.fn(async () => {})

    render(
      <ControlledSelectOptionManager
        initialOptions={[
          { key: 'opt-todo', id: 'opt-todo', name: 'Todo', color: '#64748b' },
          { key: 'opt-wip', id: 'opt-wip', name: 'In Progress', color: '#eab308' },
          { key: 'opt-done', id: 'opt-done', name: 'Done', color: '#178740' },
          { key: 'unsaved-draft', name: 'Unsaved Draft', color: '#3b6ded' },
        ]}
        onMerge={onMerge}
      />,
    )

    // Open merge panel
    fireEvent.click(screen.getByRole('button', { name: 'Merge options…' }))

    // Unsaved draft without an id is not offered as a merge source
    expect(screen.queryByRole('checkbox', { name: /Unsaved Draft/i })).toBeNull()

    // Select 2 source options
    fireEvent.click(screen.getByRole('checkbox', { name: /Todo/i }))
    fireEvent.click(screen.getByRole('checkbox', { name: /In Progress/i }))

    // Target select excludes selected source options and unsaved drafts
    const targetSelect = screen.getByLabelText('Target option') as HTMLSelectElement
    const targetOptionValues = Array.from(targetSelect.options).map((o) => o.value)
    expect(targetOptionValues).toEqual(['', 'opt-done'])

    // Pick target option
    fireEvent.change(targetSelect, { target: { value: 'opt-done' } })

    // Verify clear atomic warning summary
    expect(
      screen.getByText('Merge 2 into Done. Matching records will update immediately.'),
    ).toBeTruthy()

    // Confirm merge
    fireEvent.click(screen.getByRole('button', { name: 'Merge' }))

    await waitFor(() => {
      expect(onMerge).toHaveBeenCalledTimes(1)
    })
    expect(onMerge).toHaveBeenCalledWith(['opt-todo', 'opt-wip'], 'opt-done')

    // Panel closes and resets after merge completes
    await waitFor(() => {
      expect(screen.queryByLabelText('Target option')).toBeNull()
    })
  })

  it('hides merge controls unless onMerge is provided with at least 2 persisted options', () => {
    const { rerender } = render(
      <SelectOptionManager
        options={[
          { key: 'opt-1', id: 'opt-1', name: 'One', color: '#64748b' },
          { key: 'opt-2', id: 'opt-2', name: 'Two', color: '#3b6ded' },
        ]}
        onChange={vi.fn()}
      />,
    )
    expect(screen.queryByRole('button', { name: 'Merge options…' })).toBeNull()

    rerender(
      <SelectOptionManager
        options={[
          { key: 'opt-1', id: 'opt-1', name: 'One', color: '#64748b' },
          { key: 'unsaved', name: 'Unsaved', color: '#3b6ded' },
        ]}
        onChange={vi.fn()}
        onMerge={vi.fn()}
      />,
    )
    expect(screen.queryByRole('button', { name: 'Merge options…' })).toBeNull()
  })
})
