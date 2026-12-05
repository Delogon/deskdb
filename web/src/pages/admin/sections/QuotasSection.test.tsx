import { fireEvent, render, screen, within } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  type InstanceSetting,
  useAdminSettings,
  useAdminWorkspaces,
  useSetWorkspaceQuota,
  useUpdateAdminSettings,
  type WorkspaceEntry,
} from '../../../lib/api/admin'
import { I18nProvider } from '../../../lib/i18n'
import { QuotasSection } from './QuotasSection'

vi.mock('../../../lib/api/admin', async (original) => ({
  ...(await original<typeof import('../../../lib/api/admin')>()),
  useAdminSettings: vi.fn(),
  useUpdateAdminSettings: vi.fn(),
  useAdminWorkspaces: vi.fn(),
  useSetWorkspaceQuota: vi.fn(),
}))

const updateSettings = vi.fn()
const saveQuota = vi.fn()
const MB = 1024 * 1024

function setting(key: string, value: number): InstanceSetting {
  return { key, value, default: 0, kind: 'int', locked: false, description: '' }
}

const home: WorkspaceEntry = {
  id: 'w-1',
  name: 'Home',
  createdAt: '2026-01-01T10:00:00Z',
  memberCount: 1,
  usage: { bases: 2, records: 0, attachmentBytes: 5 * MB },
  override: { maxBases: 3 },
  effective: { maxBases: 3, maxAttachmentBytes: 100 * MB },
}

function setup() {
  vi.mocked(useAdminSettings).mockReturnValue({
    data: [setting('quota.default_bases', 0), setting('quota.default_attachment_bytes', 100 * MB)],
    isPending: false,
    error: null,
  } as never)
  vi.mocked(useUpdateAdminSettings).mockReturnValue({
    mutate: updateSettings,
    isPending: false,
    error: null,
  } as never)
  vi.mocked(useAdminWorkspaces).mockReturnValue({
    data: { items: [home], total: 1 },
    isPending: false,
    error: null,
  } as never)
  vi.mocked(useSetWorkspaceQuota).mockReturnValue({
    mutate: saveQuota,
    isPending: false,
    error: null,
  } as never)
  render(
    <I18nProvider>
      <QuotasSection />
    </I18nProvider>,
  )
}

describe('QuotasSection', () => {
  beforeAll(() => {
    if (!HTMLDialogElement.prototype.showModal) {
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
    updateSettings.mockReset()
    saveQuota.mockReset()
  })

  it('shows the defaults and saves new ones, an empty field meaning no limit', () => {
    setup()
    expect((screen.getByLabelText('Bases per workspace') as HTMLInputElement).value).toBe('')
    const storage = screen.getByLabelText(
      'Attachment storage per workspace (MB)',
    ) as HTMLInputElement
    expect(storage.value).toBe('100')
    fireEvent.change(screen.getByLabelText('Bases per workspace'), { target: { value: '5' } })
    fireEvent.change(storage, { target: { value: '' } })
    fireEvent.click(screen.getAllByRole('button', { name: 'Save' })[0] as HTMLElement)
    expect(updateSettings).toHaveBeenCalledWith(
      {
        'quota.default_bases': 5,
        'quota.default_attachment_bytes': 0,
        'quota.workspaces_per_user': 0,
      },
      expect.anything(),
    )
  })

  it('shows each workspace against the limit that applies', () => {
    setup()
    const row = screen.getByRole('row', { name: /Home/ })
    expect(within(row).getByText('2 of 3')).toBeTruthy()
    expect(within(row).getByText('5 MB of 100 MB')).toBeTruthy()
  })

  it("saves a workspace's own limits: its own value, unlimited, or the default", () => {
    setup()
    fireEvent.click(screen.getByRole('button', { name: 'Edit limits: Home' }))
    const dialog = screen.getByRole('dialog', { hidden: true })
    const [bases, storage] = within(dialog).getAllByRole('combobox', { hidden: true })
    // Its own limit of 3 bases is shown; change it, make storage unlimited.
    fireEvent.change(within(dialog).getByLabelText('Bases per workspace (Bases)'), {
      target: { value: '4' },
    })
    fireEvent.change(storage as HTMLElement, { target: { value: 'unlimited' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save', hidden: true }))
    expect(saveQuota).toHaveBeenCalledWith(
      { workspaceId: 'w-1', limits: { maxBases: 4, maxAttachmentBytes: -1 } },
      expect.anything(),
    )
    saveQuota.mockReset()
    fireEvent.change(bases as HTMLElement, { target: { value: 'default' } })
    fireEvent.change(storage as HTMLElement, { target: { value: 'default' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save', hidden: true }))
    expect(saveQuota).toHaveBeenCalledWith({ workspaceId: 'w-1', limits: {} }, expect.anything())
  })
})
