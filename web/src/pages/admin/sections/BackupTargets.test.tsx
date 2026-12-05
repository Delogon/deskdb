import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  type BackupOverview,
  useDeleteBackupTarget,
  useSaveBackupTarget,
  useTestBackupTarget,
} from '../../../lib/api/adminBackups'
import { I18nProvider } from '../../../lib/i18n'
import { loadMessages } from '../../../locales'
import { BackupTargets } from './BackupTargets'

vi.mock('../../../lib/api/adminBackups', async (original) => ({
  ...(await original<typeof import('../../../lib/api/adminBackups')>()),
  useTestBackupTarget: vi.fn(),
  useSaveBackupTarget: vi.fn(),
  useDeleteBackupTarget: vi.fn(),
}))

const hook = (mutate: unknown, extra: object = {}) =>
  ({ mutate, isPending: false, error: null, ...extra }) as never

const kinds: BackupOverview['targetKinds'] = [
  {
    kind: 'sftp',
    remote: true,
    fields: [
      { name: 'host', secret: false, required: true, multiline: false },
      { name: 'user', secret: false, required: true, multiline: false },
      { name: 'hostKey', secret: false, required: true, multiline: false },
      { name: 'password', secret: true, required: false, multiline: false },
    ],
  },
  {
    kind: 'webdav',
    remote: true,
    fields: [{ name: 'url', secret: false, required: true, multiline: false }],
  },
]

function overview(over: Partial<BackupOverview> = {}): BackupOverview {
  return { canStoreSecrets: true, targets: [], targetKinds: kinds, ...over } as BackupOverview
}

function show(o: BackupOverview) {
  return render(
    <I18nProvider>
      <BackupTargets overview={o} />
    </I18nProvider>,
  )
}

describe('BackupTargets', () => {
  const test = vi.fn()
  const save = vi.fn()
  const remove = vi.fn()
  beforeEach(() => {
    test.mockReset()
    save.mockReset()
    remove.mockReset()
    vi.mocked(useTestBackupTarget).mockReturnValue(hook(test))
    vi.mocked(useSaveBackupTarget).mockReturnValue(hook(save))
    vi.mocked(useDeleteBackupTarget).mockReturnValue(hook(remove))
  })

  it('says that backups stay on the server while there is no target', () => {
    show(overview())
    expect(screen.getByText(/No further target yet/)).toBeTruthy()
  })

  it('shows the fields of the chosen type, tests the form and saves it', () => {
    show(overview())
    fireEvent.click(screen.getByRole('button', { name: 'Add an off-site target' }))
    fireEvent.change(screen.getByLabelText(/^Host \*/), { target: { value: 'sftp.example.org' } })
    fireEvent.change(screen.getByLabelText(/^User \*/), { target: { value: 'backup' } })
    fireEvent.change(screen.getByLabelText(/^Password/), { target: { value: 'pw' } })
    fireEvent.click(screen.getByRole('button', { name: 'Test' }))
    expect(test).toHaveBeenCalledTimes(1)
    const sent = test.mock.calls[0]?.[0]
    expect(sent.target.kind).toBe('sftp')
    expect(sent.target.values).toMatchObject({
      host: 'sftp.example.org',
      user: 'backup',
      password: 'pw',
    })

    // The WebDAV type has its own fields.
    fireEvent.click(screen.getByLabelText('WebDAV folder'))
    expect(screen.getByLabelText(/^Folder URL/)).toBeTruthy()
    expect(screen.queryByLabelText(/^Host \*/)).toBeNull()
    fireEvent.change(screen.getByLabelText(/^Folder URL/), {
      target: { value: 'https://nas.example.org/b' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save target' }))
    expect(save.mock.calls[0]?.[0].body).toMatchObject({
      kind: 'webdav',
      values: { url: 'https://nas.example.org/b' },
    })
  })

  it('shows the exact failure and lets the admin pin the presented host key', () => {
    test.mockImplementation((_in, opts) =>
      opts.onSuccess({
        ok: false,
        step: 'connect',
        field: 'hostKey',
        error: 'No host key is pinned yet.',
        hostKey: { fingerprint: 'SHA256:abc', keyType: 'ssh-ed25519' },
      }),
    )
    show(overview())
    fireEvent.click(screen.getByRole('button', { name: 'Add an off-site target' }))
    fireEvent.click(screen.getByRole('button', { name: 'Test' }))
    expect(screen.getByRole('alert').textContent).toContain(
      'Failed at "connect": No host key is pinned yet.',
    )
    expect(screen.getByText(/SHA256:abc/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Pin this key' }))
    expect((screen.getByLabelText(/^Host key fingerprint/) as HTMLInputElement).value).toBe(
      'SHA256:abc',
    )
  })

  it('reports a passing test, with what the bucket protects against', () => {
    test.mockImplementation((_in, opts) => opts.onSuccess({ ok: true, protection: 'none' }))
    show(overview())
    fireEvent.click(screen.getByRole('button', { name: 'Add an off-site target' }))
    fireEvent.click(screen.getByRole('button', { name: 'Test' }))
    expect(screen.getByRole('status').textContent).toContain('It works')
    expect(screen.getByRole('status').textContent).toContain('whoever holds the keys can delete')
  })

  it('lists targets with the outcome of the last copy, keeps stored secrets and asks before removing', () => {
    const target = {
      id: 't-1',
      name: 'Office NAS',
      kind: 'sftp' as const,
      enabled: true,
      values: { host: 'nas', user: 'backup', hostKey: 'SHA256:abc' },
      secretsSet: ['password'],
      location: 'sftp://backup@nas:22/backups',
      createdAt: '2030-01-01T00:00:00Z',
      lastStatus: 'failed' as const,
      lastError: 'connection refused',
    }
    show(overview({ targets: [target] }))
    expect(screen.getByText('Office NAS')).toBeTruthy()
    expect(screen.getByText(/The last copy failed: connection refused/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Remove Office NAS' }))
    expect(remove).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: /Really remove Office NAS/ }))
    expect(remove).toHaveBeenCalledWith('t-1')
    // Editing: the secret is not shown, and left empty it is not sent.
    fireEvent.click(screen.getByRole('button', { name: 'Edit Office NAS' }))
    expect((screen.getByLabelText(/^Password/) as HTMLInputElement).value).toBe('')
    fireEvent.click(screen.getByRole('button', { name: 'Save target' }))
    expect(save.mock.calls[0]?.[0].id).toBe('t-1')
    expect(save.mock.calls[0]?.[0].body.values).not.toHaveProperty('password')
  })

  it('has a German text for every off-site string', async () => {
    const de = await loadMessages('de')
    const en = await loadMessages('en')
    for (const key of Object.keys(en).filter((k) => k.startsWith('offsite'))) {
      expect(de[key as keyof typeof de], key).toBeTruthy()
      if (
        !/^(offsiteName|offsiteFieldBucket|offsiteFieldRegion|offsiteFieldHost|offsiteFieldPort)$/.test(
          key,
        )
      ) {
        expect(de[key as keyof typeof de], key).not.toBe(en[key as keyof typeof en])
      }
    }
  })
})
