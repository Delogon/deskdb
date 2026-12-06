import { act, fireEvent, render, screen } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { useUpdateAdminSettings } from '../lib/api/admin'
import { useAgentStatus, useRefreshAgentStatus } from '../lib/api/agents'
import { useBases, useCreateApiToken, useSession } from '../lib/api/queries'
import { I18nProvider } from '../lib/i18n'
import { ConnectAgentModal } from './ConnectAgentModal'

vi.mock('../lib/api/queries', () => ({
  useBases: vi.fn(),
  useCreateApiToken: vi.fn(),
  useSession: vi.fn(),
}))
vi.mock('../lib/api/agents', () => ({
  useAgentStatus: vi.fn(),
  useRefreshAgentStatus: vi.fn(),
}))
vi.mock('../lib/api/admin', () => ({ useUpdateAdminSettings: vi.fn() }))

const create = vi.fn()
const turnOn = vi.fn()

function setup(
  opts: {
    role?: string
    isAdmin?: boolean
    enabled?: boolean
    locked?: boolean
    personalData?: boolean
  } = {},
) {
  vi.mocked(useSession).mockReturnValue({
    session: {
      user: {
        id: 'u-1',
        email: 'ada@example.org',
        name: 'Ada',
        isAdmin: opts.isAdmin ?? false,
      },
      workspaces: [
        {
          id: 'ws-1',
          name: 'Home',
          role: opts.role ?? 'editor',
          capabilities: [],
          personalData: opts.personalData ?? (opts.role === 'owner' || opts.role === 'admin'),
        },
      ],
    },
    loading: false,
  } as unknown as ReturnType<typeof useSession>)
  vi.mocked(useBases).mockReturnValue({
    data: [
      { id: 'b-1', name: 'CRM' },
      { id: 'b-2', name: 'Inventory' },
    ],
  } as unknown as ReturnType<typeof useBases>)
  vi.mocked(useCreateApiToken).mockReturnValue({
    mutate: create,
    reset: vi.fn(),
    isPending: false,
    error: null,
  } as unknown as ReturnType<typeof useCreateApiToken>)
  vi.mocked(useAgentStatus).mockReturnValue({
    data: { enabled: opts.enabled ?? true, locked: opts.locked ?? false },
  } as unknown as ReturnType<typeof useAgentStatus>)
  vi.mocked(useRefreshAgentStatus).mockReturnValue(() => {})
  vi.mocked(useUpdateAdminSettings).mockReturnValue({
    mutate: turnOn,
    isPending: false,
    error: null,
  } as unknown as ReturnType<typeof useUpdateAdminSettings>)
}

function renderModal(props: { workspaceId?: string; baseId?: string } = {}) {
  return render(
    <I18nProvider>
      <ConnectAgentModal open onClose={() => {}} {...props} />
    </I18nProvider>,
  )
}

describe('ConnectAgentModal', () => {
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
    create.mockReset()
    turnOn.mockReset()
  })

  it('defaults to this base, read only and 30 days', () => {
    setup()
    renderModal({ workspaceId: 'ws-1', baseId: 'b-1' })
    expect((screen.getByLabelText('Only this base (CRM)') as HTMLInputElement).checked).toBe(true)
    expect((screen.getByLabelText('Read only') as HTMLInputElement).checked).toBe(true)
    expect((screen.getByLabelText(/Expires after/) as HTMLSelectElement).value).toBe('30')
    fireEvent.click(screen.getByRole('button', { name: 'Create token and show the snippet' }))
    expect(create).toHaveBeenCalledWith(
      {
        name: 'Claude Code · CRM',
        expiresInDays: 30,
        grants: [{ workspaceId: 'ws-1', baseIds: ['b-1'], capabilities: ['read'] }],
      },
      expect.anything(),
    )
  })

  it('offers schema and delete only behind More, and never manage', () => {
    setup()
    renderModal({ workspaceId: 'ws-1', baseId: 'b-1' })
    const details = screen.getByText('More').closest('details') as HTMLDetailsElement
    expect(details.open).toBe(false)
    expect(screen.queryByLabelText('Everything else your role allows')).toBeNull()
    fireEvent.click(screen.getByLabelText('Read and change records'))
    fireEvent.click(screen.getByLabelText('Change tables and fields'))
    fireEvent.click(screen.getByLabelText('Delete and restore'))
    fireEvent.click(screen.getByRole('button', { name: 'Create token and show the snippet' }))
    expect(create.mock.calls[0]?.[0].grants[0].capabilities).toEqual([
      'read',
      'records',
      'schema',
      'delete',
    ])
  })

  it('offers personal data only to someone who has the permission', () => {
    setup({ role: 'editor' })
    const first = renderModal({ workspaceId: 'ws-1', baseId: 'b-1' })
    expect(screen.queryByLabelText('See personal data')).toBeNull()
    first.unmount()
    setup({ role: 'owner' })
    renderModal({ workspaceId: 'ws-1', baseId: 'b-1' })
    const box = screen.getByLabelText('See personal data') as HTMLInputElement
    expect(box.checked).toBe(false)
    // It sits behind "More", and says what it means for a provider's servers.
    expect((screen.getByText('More').closest('details') as HTMLDetailsElement).open).toBe(false)
    expect(screen.getByText(/reaches its provider’s servers/)).toBeTruthy()
  })

  it('offers personal data to an editor who was given the permission', () => {
    setup({ role: 'editor', personalData: true })
    renderModal({ workspaceId: 'ws-1', baseId: 'b-1' })
    expect(screen.getByLabelText('See personal data')).toBeTruthy()
  })

  it('needs a chosen base when it was not opened from one', () => {
    setup()
    renderModal({ workspaceId: 'ws-1' })
    fireEvent.click(screen.getByRole('button', { name: 'Create token and show the snippet' }))
    expect(screen.getByRole('alert').textContent).toContain('Choose at least one base')
    expect(create).not.toHaveBeenCalled()
    fireEvent.click(screen.getByLabelText('Inventory'))
    fireEvent.click(screen.getByRole('button', { name: 'Create token and show the snippet' }))
    expect(create.mock.calls[0]?.[0]).toMatchObject({
      name: 'Claude Code · Inventory',
      grants: [{ baseIds: ['b-2'] }],
    })
  })

  it('shows the snippet of the chosen client with the new token', () => {
    setup()
    renderModal({ workspaceId: 'ws-1', baseId: 'b-1' })
    fireEvent.click(screen.getByLabelText('Cursor'))
    fireEvent.click(screen.getByRole('button', { name: 'Create token and show the snippet' }))
    const onSuccess = create.mock.calls[0]?.[1]?.onSuccess as (c: unknown) => void
    act(() => onSuccess({ secret: 'dsk_secret', token: {} }))
    const text = (screen.getByLabelText('Snippet') as HTMLTextAreaElement).value
    expect(JSON.parse(text).mcpServers.deskdb.headers.Authorization).toBe('Bearer dsk_secret')
    expect(text).toContain(`${window.location.origin}/mcp`)
  })

  it('says that claude.ai and ChatGPT sign in through the browser', () => {
    setup()
    renderModal({ workspaceId: 'ws-1', baseId: 'b-1' })
    expect(screen.getByText(/claude\.ai and ChatGPT connect from the vendor/)).toBeTruthy()
    expect(
      screen.getByRole('link', { name: /Guide for claude\.ai/ }).getAttribute('href'),
    ).toContain('docs/agents/claude-ai.md')
    expect(screen.getByRole('link', { name: /Guide for ChatGPT/ }).getAttribute('href')).toContain(
      'docs/agents/chatgpt.md',
    )
  })

  it('lets an instance admin turn MCP on right there', () => {
    setup({ enabled: false, isAdmin: true })
    renderModal({ workspaceId: 'ws-1', baseId: 'b-1' })
    fireEvent.click(screen.getByRole('button', { name: 'Turn on AI agent access' }))
    expect(turnOn).toHaveBeenCalledWith({ 'mcp.enabled': true }, expect.anything())
  })

  it('sends everyone else to their administrator', () => {
    setup({ enabled: false, isAdmin: false })
    renderModal({ workspaceId: 'ws-1', baseId: 'b-1' })
    expect(screen.getByText(/Ask your administrator/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Turn on AI agent access' })).toBeNull()
  })

  it('says nothing about the switch while it is on', () => {
    setup({ enabled: true })
    renderModal({ workspaceId: 'ws-1', baseId: 'b-1' })
    expect(screen.queryByText(/switch for them is off/)).toBeNull()
  })
})
