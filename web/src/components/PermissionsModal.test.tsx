import { fireEvent, render, screen } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { type BasePermissions, useBasePermissions, useChangePermissions } from '../lib/api/queries'
import { I18nProvider } from '../lib/i18n'
import { PermissionsModal } from './PermissionsModal'
import { ToastProvider } from './Toast'

vi.mock('../lib/api/queries', () => ({
  useBasePermissions: vi.fn(),
  useChangePermissions: vi.fn(),
}))

const permissions: BasePermissions = {
  baseId: 'base-1',
  members: [
    { userId: 'u-1', name: 'Ada', email: 'ada@example.org', workspaceRole: 'owner' },
    {
      userId: 'u-2',
      name: 'Grace',
      email: 'grace@example.org',
      workspaceRole: 'editor',
      baseRole: 'viewer',
    },
  ],
  tables: [
    {
      tableId: 'tbl-1',
      name: 'Staff',
      access: { editor: 'edit', commenter: 'edit', viewer: 'hide' },
      fields: [
        {
          fieldId: 'fld-name',
          name: 'Name',
          type: 'text',
          isPrimary: true,
          access: { editor: 'edit', commenter: 'edit', viewer: 'edit' },
        },
        {
          fieldId: 'fld-salary',
          name: 'Salary',
          type: 'number',
          isPrimary: false,
          access: { editor: 'read_only', commenter: 'hide', viewer: 'hide' },
        },
      ],
    },
  ],
}

const mutate = vi.fn()

function renderModal() {
  render(
    <I18nProvider>
      <ToastProvider>
        <PermissionsModal open onClose={() => {}} baseId="base-1" baseName="HR" />
      </ToastProvider>
    </I18nProvider>,
  )
}

describe('PermissionsModal', () => {
  beforeAll(() => {
    if (typeof HTMLDialogElement !== 'undefined' && !HTMLDialogElement.prototype.showModal) {
      HTMLDialogElement.prototype.showModal = function showModal() {
        this.setAttribute('open', '')
      }
      HTMLDialogElement.prototype.close = function close() {
        this.removeAttribute('open')
      }
    }
  })

  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    mutate.mockReset()
    vi.mocked(useBasePermissions).mockReturnValue({
      data: permissions,
      error: null,
    } as unknown as ReturnType<typeof useBasePermissions>)
    vi.mocked(useChangePermissions).mockReturnValue({
      mutate,
      isPending: false,
      error: null,
    } as unknown as ReturnType<typeof useChangePermissions>)
  })

  it('lets only restricted members get a role in the base', () => {
    renderModal()
    expect(screen.queryByLabelText('Role of Ada in this base')).toBeNull()
    const grace = screen.getByLabelText('Role of Grace in this base') as HTMLSelectElement
    expect(grace.value).toBe('viewer')
    fireEvent.change(grace, { target: { value: 'workspace' } })
    expect(mutate).toHaveBeenCalledWith(
      { kind: 'baseRole', userId: 'u-2', role: 'workspace' },
      expect.anything(),
    )
  })

  it('saves the rules of a table with its narrowed fields only', () => {
    renderModal()
    const editorAccess = screen.getByLabelText(/Access of Editor to Staff/) as HTMLSelectElement
    fireEvent.change(editorAccess, { target: { value: 'hide' } })
    fireEvent.click(screen.getByRole('button', { name: 'Fields of Staff' }))
    const salary = screen.getByLabelText(/Access of Viewer to Salary/) as HTMLSelectElement
    expect(salary.value).toBe('hide')
    fireEvent.click(screen.getByRole('button', { name: 'Save rules of Staff' }))
    expect(mutate).toHaveBeenCalledWith(
      {
        kind: 'table',
        tableId: 'tbl-1',
        body: {
          access: { editor: 'hide', commenter: 'edit', viewer: 'hide' },
          fields: [
            {
              fieldId: 'fld-salary',
              access: { editor: 'read_only', commenter: 'hide', viewer: 'hide' },
            },
          ],
        },
      },
      expect.anything(),
    )
  })

  it('never offers to hide the primary field', () => {
    renderModal()
    fireEvent.click(screen.getByRole('button', { name: 'Fields of Staff' }))
    const name = screen.getByLabelText(/Access of Viewer to Name/) as HTMLSelectElement
    const values = Array.from(name.options).map((o) => o.value)
    expect(values).toEqual(['edit', 'read_only'])
  })
})
