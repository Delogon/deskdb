import { render, screen, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useAdminWorkspaces, type WorkspaceEntry } from '../../../lib/api/admin'
import { I18nProvider } from '../../../lib/i18n'
import { WorkspacesSection } from './WorkspacesSection'

vi.mock('../../../lib/api/admin', async (original) => ({
  ...(await original<typeof import('../../../lib/api/admin')>()),
  useAdminWorkspaces: vi.fn(),
}))

const home: WorkspaceEntry = {
  id: 'w-1',
  name: 'Home',
  createdAt: '2026-01-01T10:00:00Z',
  owner: { id: 'u-1', name: 'Ada', email: 'ada@example.org' },
  memberCount: 3,
  usage: { bases: 2, records: 1500, attachmentBytes: 3 * 1024 * 1024 },
  override: {},
  effective: {},
}

function setup(items: WorkspaceEntry[]) {
  vi.mocked(useAdminWorkspaces).mockReturnValue({
    data: { items, total: items.length },
    isPending: false,
    error: null,
  } as never)
  render(
    <I18nProvider>
      <WorkspacesSection />
    </I18nProvider>,
  )
}

describe('WorkspacesSection', () => {
  beforeEach(() => localStorage.setItem('deskdb_locale', 'en'))

  it('lists owner, members, bases, records and attachment bytes', () => {
    setup([
      home,
      {
        ...home,
        id: 'w-2',
        name: 'Empty',
        owner: undefined,
        usage: { bases: 0, records: 0, attachmentBytes: 0 },
      },
    ])
    const rows = screen.getAllByRole('row')
    const first = within(rows[1] as HTMLElement)
    expect(first.getByText('Home')).toBeTruthy()
    expect(first.getByText('Ada (ada@example.org)')).toBeTruthy()
    expect(first.getByText('3')).toBeTruthy()
    expect(first.getByText('2')).toBeTruthy()
    expect(first.getByText('1,500')).toBeTruthy()
    expect(first.getByText('3 MB')).toBeTruthy()
    const second = within(rows[2] as HTMLElement)
    expect(second.getByText('—')).toBeTruthy()
    expect(second.getByText('0 B')).toBeTruthy()
  })

  it('says so when nothing matches', () => {
    setup([])
    expect(screen.getByText('No workspaces match.')).toBeTruthy()
  })
})
