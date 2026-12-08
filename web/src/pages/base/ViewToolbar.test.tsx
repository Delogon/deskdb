import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../lib/i18n'
import { cleanupMenus, openMenu } from '../../test/menu'
import { ViewToolbar } from './ViewToolbar'

vi.mock('../../components/ViewSwitcher', () => ({
  ViewSwitcher: () => <button type="button">Grid view</button>,
}))
vi.mock('../../components/GridOrganizeToolbar', () => ({
  GridOrganizeToolbar: () => <div role="toolbar">Organise</div>,
}))

function renderToolbar(overrides: Record<string, unknown> = {}) {
  const props = {
    tableId: 'table-1',
    tableLoaded: true,
    view: { id: 'view-1', locked: false },
    views: [],
    kind: { loadsRecords: true, gridToolbar: true, grouping: true },
    viewActions: { pending: false },
    permissions: {
      canWrite: true,
      canEditSchema: true,
      canEditViews: true,
      canShare: true,
      canImport: true,
    },
    config: {},
    save: vi.fn(),
    fields: [],
    columns: [{ id: 'a' }, { id: 'b' }],
    groups: [],
    sorts: [],
    filter: undefined,
    search: '',
    onSearch: vi.fn(),
    rowHeight: 'medium',
    frozenCount: 0,
    collapse: { onAll: vi.fn(), onNone: vi.fn() },
    findRequest: 0,
    users: undefined,
    history: { canUndo: true, canRedo: false, saving: false, creating: false, move: vi.fn() },
    viewSaving: false,
    saving: false,
    onAddRecord: vi.fn(),
    onAddField: vi.fn(),
    onTransfer: vi.fn(),
    onKeyboardHelp: vi.fn(),
    ...overrides,
  }
  render(
    <I18nProvider>
      {/* biome-ignore lint/suspicious/noExplicitAny: a partial view model is enough here */}
      <ViewToolbar {...(props as any)} />
    </I18nProvider>,
  )
  return props
}

describe('ViewToolbar', () => {
  afterEach(cleanupMenus)

  beforeEach(() => localStorage.setItem('deskdb_locale', 'en'))

  it('is one row that scrolls sideways instead of wrapping', () => {
    renderToolbar()
    const row = screen.getByRole('button', { name: /^Add record/ }).closest('.overflow-x-auto')
    expect(row).toBeTruthy()
    expect(row?.className).toContain('flex-nowrap')
    expect(row?.className).not.toContain('flex-wrap')
  })

  it('keeps row height and frozen columns in the view settings', async () => {
    const props = renderToolbar()
    expect(screen.queryByLabelText('Row height')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'View settings' }))
    const popup = await screen.findByRole('dialog', { name: 'View settings' })
    fireEvent.change(within(popup).getByLabelText('Row height'), { target: { value: 'tall' } })
    expect(props.save).toHaveBeenCalledTimes(1)
    fireEvent.change(within(popup).getByLabelText('Frozen columns'), { target: { value: '2' } })
    expect(props.save).toHaveBeenCalledTimes(2)
  })

  it('reaches import, export, keyboard help and screen reader mode from the more menu', async () => {
    const props = renderToolbar()
    openMenu('More toolbar actions')
    const menu = await screen.findByRole('menu', { name: 'More toolbar actions' })
    expect(
      within(menu)
        .getAllByRole('menuitem')
        .map((item) => item.textContent),
    ).toEqual(['Import', 'Export', 'Keyboard shortcuts'])
    expect(within(menu).getByRole('menuitemcheckbox', { name: 'Screen reader mode' })).toBeTruthy()
    fireEvent.click(within(menu).getByRole('menuitem', { name: 'Export' }))
    expect(props.onTransfer).toHaveBeenCalledWith('export')
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
  })

  it('keeps undo and redo as buttons', () => {
    const props = renderToolbar()
    fireEvent.click(screen.getByRole('button', { name: 'Undo record change' }))
    expect(props.history.move).toHaveBeenCalledWith(false)
    expect(
      screen.getByRole('button', { name: 'Redo record change' }).hasAttribute('disabled'),
    ).toBe(true)
  })
})
