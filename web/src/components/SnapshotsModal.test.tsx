import { fireEvent, render, screen } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import * as snapshotApi from '../lib/api/snapshots'
import { I18nProvider } from '../lib/i18n'
import { formatBytes, SnapshotsModal } from './SnapshotsModal'

vi.mock('@tanstack/react-query', async (original) => ({
  ...(await original<typeof import('@tanstack/react-query')>()),
  useQueryClient: () => ({ invalidateQueries: vi.fn() }),
}))
vi.mock('../lib/api/queries', () => ({
  useSession: () => ({
    session: { workspaces: [{ id: 'w-1', name: 'Home', role: 'owner' }] },
  }),
}))
vi.mock('../lib/api/snapshots', async (original) => ({
  ...(await original<typeof import('../lib/api/snapshots')>()),
  useSnapshots: vi.fn(),
  useSnapshotRuns: vi.fn(),
  useSnapshotSettings: vi.fn(),
  useTakeSnapshot: vi.fn(),
  useRestoreSnapshot: vi.fn(),
  useForkSnapshot: vi.fn(),
  useDeleteSnapshot: vi.fn(),
  useSaveSnapshotSettings: vi.fn(),
}))

const take = vi.fn()
const restore = vi.fn()
const mutation = (mutate: ReturnType<typeof vi.fn>) => ({
  mutate,
  isPending: false,
  error: null,
})

const snapshot = {
  id: 's-1',
  baseId: 'b-1',
  name: 'Before the mess',
  kind: 'manual',
  state: 'ready',
  sizeBytes: 2048,
  authorName: 'Ada',
  createdAt: '2026-12-01T10:00:00Z',
}

function setup(runs: unknown[] = []) {
  vi.mocked(snapshotApi.useSnapshots).mockReturnValue({ data: [snapshot] } as never)
  vi.mocked(snapshotApi.useSnapshotRuns).mockReturnValue({ data: runs } as never)
  vi.mocked(snapshotApi.useSnapshotSettings).mockReturnValue({
    data: { daily: false, retention: 7 },
  } as never)
  vi.mocked(snapshotApi.useTakeSnapshot).mockReturnValue(mutation(take) as never)
  vi.mocked(snapshotApi.useRestoreSnapshot).mockReturnValue(mutation(restore) as never)
  vi.mocked(snapshotApi.useForkSnapshot).mockReturnValue(mutation(vi.fn()) as never)
  vi.mocked(snapshotApi.useDeleteSnapshot).mockReturnValue(mutation(vi.fn()) as never)
  vi.mocked(snapshotApi.useSaveSnapshotSettings).mockReturnValue(mutation(vi.fn()) as never)
  render(
    <I18nProvider>
      <SnapshotsModal open onClose={() => {}} baseId="b-1" baseName="Projects" workspaceId="w-1" />
    </I18nProvider>,
  )
}

beforeAll(() => {
  HTMLDialogElement.prototype.showModal ??= function showModal(this: HTMLDialogElement) {
    this.setAttribute('open', '')
  }
  HTMLDialogElement.prototype.close ??= function close(this: HTMLDialogElement) {
    this.removeAttribute('open')
  }
})
beforeEach(() => vi.clearAllMocks())

describe('SnapshotsModal', () => {
  it('lists snapshots with size and author and takes one by name', () => {
    setup()
    expect(screen.getByText('Before the mess')).toBeTruthy()
    expect(screen.getByText('2.0 KiB')).toBeTruthy()
    expect(screen.getByText('Ada')).toBeTruthy()
    fireEvent.change(screen.getByLabelText('Snapshot name'), { target: { value: 'Friday' } })
    fireEvent.click(screen.getByRole('button', { name: 'Take snapshot' }))
    expect(take).toHaveBeenCalledWith('Friday', expect.anything())
  })

  it('asks before it restores and says what stays', () => {
    setup()
    fireEvent.click(screen.getByRole('button', { name: 'Restore' }))
    expect(screen.getByText(/A snapshot of the current state is taken first/)).toBeTruthy()
    expect(restore).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Restore the base' }))
    expect(restore).toHaveBeenCalledWith('s-1', expect.anything())
  })

  it('shows the progress of a running restore and blocks further jobs', () => {
    setup([
      {
        id: 'r-1',
        op: 'restore',
        state: 'running',
        phase: 'Restoring',
        percent: 42,
        baseId: 'b-1',
      },
    ])
    expect(screen.getByRole('progressbar', { name: 'Restoring' })).toBeTruthy()
    expect((screen.getByRole('button', { name: 'Restore' }) as HTMLButtonElement).disabled).toBe(
      true,
    )
  })

  it('formats sizes', () => {
    expect(formatBytes(10)).toBe('10 B')
    expect(formatBytes(3 * 1024 * 1024)).toBe('3.0 MiB')
  })
})
