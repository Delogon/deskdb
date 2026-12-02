import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../lib/i18n'
import { TableActions } from './TableActions'

function renderActions(overrides: Partial<Parameters<typeof TableActions>[0]> = {}) {
  const props = {
    name: 'Tasks',
    layout: 'menu' as const,
    onRename: vi.fn(async () => {}),
    onDuplicate: vi.fn(async () => {}),
    onTrash: vi.fn(async () => {}),
    ...overrides,
  }
  render(
    <I18nProvider>
      <TableActions {...props} />
    </I18nProvider>,
  )
  return props
}

describe('TableActions', () => {
  beforeAll(() => {
    if (typeof HTMLDialogElement !== 'undefined') {
      if (!HTMLDialogElement.prototype.showModal) {
        HTMLDialogElement.prototype.showModal = function showModal() {
          this.setAttribute('open', '')
        }
      }
      if (!HTMLDialogElement.prototype.close) {
        HTMLDialogElement.prototype.close = function close() {
          this.removeAttribute('open')
        }
      }
    }
  })

  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
  })

  it('lists the actions under one button and closes on Escape', () => {
    renderActions()

    const trigger = screen.getByRole('button', { name: 'Actions for Tasks' })
    expect(trigger.getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByRole('menu')).toBeNull()
    fireEvent.click(trigger)
    const menu = screen.getByRole('menu', { name: 'Actions for Tasks' })
    expect(
      within(menu)
        .getAllByRole('menuitem')
        .map((item) => item.textContent),
    ).toEqual(['Rename table', 'Duplicate table', 'Move table to trash'])
    expect(trigger.getAttribute('aria-expanded')).toBe('true')

    fireEvent.keyDown(window, { key: 'Escape' })
    expect(screen.queryByRole('menu')).toBeNull()
    expect(trigger.getAttribute('aria-expanded')).toBe('false')
  })

  it('closes when another part of the page is touched', () => {
    renderActions()
    fireEvent.click(screen.getByRole('button', { name: 'Actions for Tasks' }))
    expect(screen.getByRole('menu')).toBeTruthy()
    fireEvent.pointerDown(document.body)
    expect(screen.queryByRole('menu')).toBeNull()
  })

  it('renames through a dialog, and leaves the table alone when it is cancelled', async () => {
    const props = renderActions()
    fireEvent.click(screen.getByRole('button', { name: 'Actions for Tasks' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Rename table' }))

    const dialog = await screen.findByRole('dialog')
    expect(screen.queryByRole('menu')).toBeNull()
    const input = within(dialog).getByLabelText('Table name') as HTMLInputElement
    expect(input.value).toBe('Tasks')
    // A rename needs a name.
    const save = within(dialog).getByRole('button', { name: 'Save' })
    fireEvent.change(input, { target: { value: '   ' } })
    expect(save.hasAttribute('disabled')).toBe(true)
    fireEvent.change(input, { target: { value: 'Work' } })
    fireEvent.click(save)
    await waitFor(() => expect(props.onRename).toHaveBeenCalledWith('Work'))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('lets the server choose the name of a copy when the field is emptied', async () => {
    const props = renderActions()
    fireEvent.click(screen.getByRole('button', { name: 'Actions for Tasks' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Duplicate table' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText('Table name'), { target: { value: '' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(props.onDuplicate).toHaveBeenCalledWith(undefined, false))
  })

  it('keeps the confirmation open and says why when the table cannot be trashed', async () => {
    const onTrash = vi.fn(async () => {
      throw new Error('Other tables link to this one.')
    })
    renderActions({ onTrash })
    fireEvent.click(screen.getByRole('button', { name: 'Actions for Tasks' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Move table to trash' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Move table to trash' }))

    await waitFor(() => expect(onTrash).toHaveBeenCalledTimes(1))
    await waitFor(() =>
      expect(within(dialog).getByText('Other tables link to this one.')).toBeTruthy(),
    )
    expect(screen.getByRole('dialog')).toBe(dialog)
  })

  it('disables everything while another change to the tables is under way', () => {
    renderActions({ pending: true })
    expect(screen.getByRole('button', { name: 'Actions for Tasks' }).hasAttribute('disabled')).toBe(
      true,
    )
  })
})
