import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  type InstanceSetting,
  useAdminSettings,
  useUpdateAdminSettings,
} from '../../../lib/api/admin'
import { useAgentTokens, useRevokeAgentToken } from '../../../lib/api/agents'
import { I18nProvider } from '../../../lib/i18n'
import { AgentsSection, mcpAddress } from './AgentsSection'

vi.mock('../../../lib/api/admin', async (original) => ({
  ...(await original<typeof import('../../../lib/api/admin')>()),
  useAdminSettings: vi.fn(),
  useUpdateAdminSettings: vi.fn(),
}))

vi.mock('../../../lib/api/agents', () => ({
  useAgentTokens: vi.fn(),
  useRevokeAgentToken: vi.fn(),
}))

vi.mock('./OAuthPanel', () => ({ OAuthPanel: () => null })) // M6-A14: has its own test

const mutate = vi.fn()
const revoke = vi.fn()
const agentToken = {
  id: 'tok-1',
  name: 'Claude Code · CRM',
  kind: 'personal',
  hint: 'Q8pY',
  ownerName: 'Ada',
  ownerEmail: 'ada@example.org',
  grants: [
    {
      workspaceId: 'ws-1',
      workspaceName: 'Home',
      allBases: false,
      bases: ['CRM'],
      capabilities: ['read', 'records'],
    },
  ],
  createdAt: '2026-12-01T10:00:00Z',
  expiresAt: '2099-01-01T10:00:00Z',
  lastUsedAt: '2026-12-05T10:00:00Z',
}

function setup(value: boolean, extra: Partial<InstanceSetting> = {}, tokens: unknown[] = []) {
  vi.mocked(useAgentTokens).mockReturnValue({ data: tokens, error: null } as never)
  vi.mocked(useRevokeAgentToken).mockReturnValue({
    mutate: revoke,
    isPending: false,
    error: null,
  } as never)
  vi.mocked(useAdminSettings).mockReturnValue({
    data: [
      {
        key: 'mcp.enabled',
        value,
        default: false,
        kind: 'bool',
        locked: false,
        description: '',
        ...extra,
      },
    ],
    isPending: false,
    error: null,
  } as never)
  vi.mocked(useUpdateAdminSettings).mockReturnValue({
    mutate,
    isPending: false,
    error: null,
  } as never)
  render(
    <I18nProvider>
      <AgentsSection />
    </I18nProvider>,
  )
}

describe('AgentsSection', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    mutate.mockReset()
    revoke.mockReset()
  })

  it('is off by default and shows the address and what turning it on exposes', () => {
    setup(false)
    expect((screen.getByRole('checkbox') as HTMLInputElement).checked).toBe(false)
    expect((screen.getByLabelText('Address for AI clients') as HTMLInputElement).value).toBe(
      `${window.location.origin}/mcp`,
    )
    expect(screen.getByText(/opens the address below to anyone holding an API token/)).toBeTruthy()
    expect(screen.getByText('Not available while the switch is off.')).toBeTruthy()
  })

  it('stores the switch', () => {
    setup(false)
    fireEvent.click(screen.getByRole('checkbox'))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(mutate).toHaveBeenCalledWith({ 'mcp.enabled': true }, expect.anything())
  })

  it('cannot be changed while the environment sets it', () => {
    setup(true, { locked: true, env: 'DESKDB_MCP_ENABLED' })
    expect((screen.getByRole('checkbox') as HTMLInputElement).disabled).toBe(true)
    expect(screen.getByText(/DESKDB_MCP_ENABLED/)).toBeTruthy()
  })

  it('builds the address from the origin', () => {
    expect(mcpAddress('https://db.example.org/')).toBe('https://db.example.org/mcp')
  })

  it('lists the tokens used through MCP with owner and reach, and revokes one', () => {
    setup(true, {}, [agentToken])
    expect(screen.getByText('Claude Code · CRM')).toBeTruthy()
    expect(screen.getByText('Owner: Ada (ada@example.org)')).toBeTruthy()
    expect(screen.getByText(/Home: Read \+ Records · CRM/)).toBeTruthy()
    expect(screen.getByText(/Last used/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Revoke Claude Code · CRM' }))
    expect(revoke).toHaveBeenCalledWith('tok-1', expect.anything())
  })

  it('says when no token was used', () => {
    setup(true)
    expect(screen.getByText('No token was used through MCP in the last 30 days.')).toBeTruthy()
  })
})
