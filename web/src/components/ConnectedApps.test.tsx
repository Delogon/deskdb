import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useEndOAuthConnection, useOAuthConnections } from '../lib/api/oauth'
import { useBases, useSession } from '../lib/api/queries'
import { I18nProvider } from '../lib/i18n'
import { ConnectedApps } from './ConnectedApps'

vi.mock('../lib/api/queries', () => ({ useBases: vi.fn(), useSession: vi.fn() }))
vi.mock('../lib/api/oauth', () => ({
  useOAuthConnections: vi.fn(),
  useEndOAuthConnection: vi.fn(),
}))

const end = vi.fn()
const connection = {
  id: 'conn-1',
  client: {
    id: 'c-1',
    name: 'Claude',
    redirectHost: 'claude.ai',
    registration: 'metadata',
    metadataUrl: 'https://claude.ai/oauth/client.json',
  },
  grants: [{ workspaceId: 'ws-1', baseIds: ['b-1'], capabilities: ['read', 'records'] }],
  createdAt: '2026-12-01T10:00:00Z',
  expiresAt: '2099-01-01T10:00:00Z',
  lastUsedAt: '2026-12-05T10:00:00Z',
}

function setup(data: unknown[]) {
  vi.mocked(useSession).mockReturnValue({
    session: { user: { id: 'u' }, workspaces: [{ id: 'ws-1', name: 'Home', role: 'editor' }] },
  } as never)
  vi.mocked(useBases).mockReturnValue({ data: [{ id: 'b-1', name: 'CRM' }] } as never)
  vi.mocked(useOAuthConnections).mockReturnValue({ data, error: null } as never)
  vi.mocked(useEndOAuthConnection).mockReturnValue({
    mutate: end,
    isPending: false,
    error: null,
  } as never)
  return render(
    <I18nProvider>
      <ConnectedApps />
    </I18nProvider>,
  )
}

describe('ConnectedApps', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    end.mockReset()
  })

  it('shows client, bases and capabilities in words, since when and last use', () => {
    setup([connection])
    expect(screen.getByText('Claude')).toBeTruthy()
    expect(screen.getByText('claude.ai')).toBeTruthy()
    expect(screen.getByText('Identified by claude.ai')).toBeTruthy()
    expect(screen.getByText('Home: Read + Records · CRM')).toBeTruthy()
    expect(screen.getByText(/Connected .*2026/)).toBeTruthy()
    expect(screen.getByText(/Last used .*2026/)).toBeTruthy()
  })

  it('tells a self-registered app from one with a metadata document', () => {
    setup([
      {
        ...connection,
        client: { ...connection.client, registration: 'dynamic', metadataUrl: undefined },
      },
    ])
    expect(screen.getByText('Registered itself, not verified')).toBeTruthy()
    expect(screen.queryByText(/Identified by/)).toBeNull()
  })

  it('says when an app was never used', () => {
    setup([{ ...connection, lastUsedAt: undefined }])
    expect(screen.getByText(/Never used/)).toBeTruthy()
  })

  it('disconnects with one click', () => {
    setup([connection])
    fireEvent.click(screen.getByRole('button', { name: 'Disconnect Claude' }))
    expect(end).toHaveBeenCalledWith('conn-1', expect.anything())
  })

  it('says so when no app is connected', () => {
    setup([])
    expect(screen.getByText('No app is connected.')).toBeTruthy()
  })
})
