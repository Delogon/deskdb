import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useAdminSettings, useUpdateAdminSettings } from '../../../lib/api/admin'
import { useAdminOAuthClients, useRemoveAdminOAuthClient } from '../../../lib/api/oauth'
import { I18nProvider } from '../../../lib/i18n'
import { OAuthPanel } from './OAuthPanel'

vi.mock('../../../lib/api/admin', async (original) => ({
  ...(await original<typeof import('../../../lib/api/admin')>()),
  useAdminSettings: vi.fn(),
  useUpdateAdminSettings: vi.fn(),
}))
vi.mock('../../../lib/api/oauth', () => ({
  useAdminOAuthClients: vi.fn(),
  useRemoveAdminOAuthClient: vi.fn(),
}))

const update = vi.fn()
const remove = vi.fn()
const client = {
  id: 'c-1',
  name: 'Claude',
  redirectHost: 'claude.ai',
  registration: 'metadata',
  metadataUrl: 'https://claude.ai/oauth/client.json',
  connections: 3,
  blocked: false,
  createdAt: '2026-12-01T10:00:00Z',
}

function setup(
  opts: { mcp?: boolean; oauth?: boolean; withSetting?: boolean; clients?: unknown[] } = {},
) {
  const item = (key: string, value: boolean) => ({
    key,
    value,
    default: false,
    kind: 'bool',
    locked: false,
    description: '',
  })
  vi.mocked(useAdminSettings).mockReturnValue({
    data: [
      item('mcp.enabled', opts.mcp ?? true),
      ...(opts.withSetting === false ? [] : [item('oauth.enabled', opts.oauth ?? false)]),
    ],
    isPending: false,
    error: null,
  } as never)
  vi.mocked(useUpdateAdminSettings).mockReturnValue({
    mutate: update,
    isPending: false,
    error: null,
  } as never)
  vi.mocked(useAdminOAuthClients).mockReturnValue({
    data: opts.clients ?? [client],
    error: null,
  } as never)
  vi.mocked(useRemoveAdminOAuthClient).mockReturnValue({
    mutate: remove,
    reset: vi.fn(),
    isPending: false,
    error: null,
  } as never)
  render(
    <I18nProvider>
      <OAuthPanel />
    </I18nProvider>,
  )
}

describe('OAuthPanel', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    update.mockReset()
    remove.mockReset()
  })

  it('explains what the switch needs and turns it on', () => {
    setup()
    expect(screen.getByText(/DESKDB_PUBLIC_ORIGIN/)).toBeTruthy()
    const box = screen.getByLabelText('Let hosted AI apps connect with OAuth') as HTMLInputElement
    expect(box.checked).toBe(false)
    fireEvent.click(box)
    expect(update).toHaveBeenCalledWith({ 'oauth.enabled': true }, expect.anything())
  })

  it('keeps the switch off while AI agents are off', () => {
    setup({ mcp: false })
    expect(
      (screen.getByLabelText('Let hosted AI apps connect with OAuth') as HTMLInputElement).disabled,
    ).toBe(true)
  })

  it('says when the build has no OAuth setting', () => {
    setup({ withSetting: false })
    expect(screen.getByText('OAuth is not available in this build.')).toBeTruthy()
  })

  it('lists clients with their connections and removes one after a confirmation', () => {
    setup()
    expect(screen.getByText('Claude')).toBeTruthy()
    expect(screen.getByText('Connections: 3')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Remove and block Claude' }))
    expect(remove).not.toHaveBeenCalled()
    const dialog = screen.getByRole('alertdialog')
    expect(dialog.textContent).toContain('Its 3 connections end at once')
    fireEvent.click(screen.getAllByRole('button', { name: 'Remove and block' })[0] as HTMLElement)
    expect(remove).toHaveBeenCalledWith('c-1', expect.anything())
  })

  it('shows who vouches for each client, so a copy with the same name stands out', () => {
    setup({
      clients: [
        client,
        {
          ...client,
          id: 'c-2',
          metadataUrl: 'https://cdn-attacker.example/claude.json',
        },
        { ...client, id: 'c-3', registration: 'dynamic', metadataUrl: undefined },
      ],
    })
    expect(screen.getByText('Identified by claude.ai')).toBeTruthy()
    expect(screen.getByText('Identified by cdn-attacker.example')).toBeTruthy()
    expect(screen.getByText('Registered itself, not verified')).toBeTruthy()
  })

  it('shows a blocked client without a remove button', () => {
    setup({ clients: [{ ...client, blocked: true }] })
    expect(screen.getByText('Blocked')).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Remove and block/ })).toBeNull()
  })

  it('says so when no app asked to connect', () => {
    setup({ clients: [] })
    expect(screen.getByText('No app has asked to connect yet.')).toBeTruthy()
  })
})
