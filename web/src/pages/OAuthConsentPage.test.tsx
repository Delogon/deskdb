import { act, fireEvent, render, screen } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '../lib/api/errors'
import {
  useApproveOAuthRequest,
  useBasesOfWorkspaces,
  useDenyOAuthRequest,
  useOAuthRequest,
} from '../lib/api/oauth'
import { useSession } from '../lib/api/queries'
import { I18nProvider } from '../lib/i18n'
import { leaveFor } from '../lib/oauthRedirect'
import { OAuthConsentPage } from './OAuthConsentPage'

vi.mock('../lib/api/queries', () => ({ useSession: vi.fn() }))
vi.mock('../components/ReauthPrompt', () => ({
  ReauthPrompt: ({ onDone }: { onDone: () => void }) => (
    <button type="button" onClick={onDone}>
      Confirm it is you
    </button>
  ),
}))
vi.mock('../lib/api/oauth', () => ({
  useOAuthRequest: vi.fn(),
  useApproveOAuthRequest: vi.fn(),
  useDenyOAuthRequest: vi.fn(),
  useBasesOfWorkspaces: vi.fn(),
}))
vi.mock('../lib/oauthRedirect', async (original) => ({
  ...(await original<typeof import('../lib/oauthRedirect')>()),
  leaveFor: vi.fn(),
}))

const approve = vi.fn()
const deny = vi.fn()

interface Setup {
  asked?: string[]
  host?: string
  registration?: 'metadata' | 'dynamic'
  metadataUrl?: string
  uri?: string
  role?: string
  personalData?: boolean
  bases?: { id: string; name: string }[]
  workspaces?: number
  request?: unknown
}

function setup(o: Setup = {}) {
  const wsCount = o.workspaces ?? 1
  const workspaces = Array.from({ length: wsCount }, (_, i) => ({
    id: `ws-${i + 1}`,
    name: i === 0 ? 'Home' : 'Work',
    role: o.role ?? 'editor',
    personalData: o.personalData ?? (o.role === 'owner' || o.role === 'admin'),
    capabilities: [],
  }))
  vi.mocked(useSession).mockReturnValue({
    session: {
      user: { id: 'u', email: 'ada@example.org', name: 'Ada', isAdmin: false },
      workspaces,
    },
    loading: false,
  } as never)
  const bases = o.bases ?? [
    { id: 'b-1', name: 'CRM' },
    { id: 'b-2', name: 'Inventory' },
  ]
  vi.mocked(useBasesOfWorkspaces).mockReturnValue(
    workspaces.map((_, i) => ({ data: i === 0 ? bases : [], isPending: false })) as never,
  )
  vi.mocked(useOAuthRequest).mockReturnValue(
    (o.request ?? {
      isPending: false,
      error: null,
      data: {
        client: {
          id: 'c-1',
          name: 'Claude',
          uri: o.uri ?? 'https://claude.ai',
          redirectHost: o.host ?? 'claude.ai',
          registration: o.registration ?? 'metadata',
          metadataUrl:
            (o.registration ?? 'metadata') === 'metadata'
              ? (o.metadataUrl ?? 'https://claude.ai/oauth/client.json')
              : undefined,
        },
        requestedCapabilities: o.asked ?? ['read', 'records'],
        expiresAt: '2099-01-01T00:00:00Z',
      },
    }) as never,
  )
  vi.mocked(useApproveOAuthRequest).mockReturnValue({ mutate: approve, isPending: false } as never)
  vi.mocked(useDenyOAuthRequest).mockReturnValue({ mutate: deny, isPending: false } as never)
}

function renderPage(requestId = 'req_1') {
  return render(
    <I18nProvider>
      <OAuthConsentPage requestId={requestId} />
    </I18nProvider>,
  )
}

const box = (name: string | RegExp) => screen.getByRole('checkbox', { name }) as HTMLInputElement

describe('OAuthConsentPage', () => {
  beforeAll(() => {
    if (typeof HTMLDialogElement !== 'undefined' && !HTMLDialogElement.prototype.showModal) {
      HTMLDialogElement.prototype.showModal = function showModal() {
        this.setAttribute('open', '')
      }
    }
  })
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    approve.mockReset()
    deny.mockReset()
    vi.mocked(leaveFor).mockReset()
  })

  it('names the app and the host in full and shows no remote image', () => {
    setup()
    const { container } = renderPage()
    expect(screen.getByRole('heading', { name: 'Claude asks to use DeskDB for you.' })).toBeTruthy()
    expect(screen.getByTestId('redirect-host').textContent).toBe('claude.ai')
    expect(container.querySelector('img, picture, svg image, a[href^="http"]')).toBeNull()
    expect(screen.getByTestId('identified-by').textContent).toBe('Identified by claude.ai')
    expect(screen.getByText(/described by a public document on claude\.ai/)).toBeTruthy()
    expect(screen.getByText('https://claude.ai')).toBeTruthy()
  })

  it('names the host of the metadata document, which vouches for the name', () => {
    // A copy calls itself Claude and gives claude.ai as its home page; only
    // the document's host is checked, so that is what the screen shows.
    setup({ metadataUrl: 'https://cdn-attacker.example/claude.json' })
    renderPage()
    expect(screen.getByRole('heading', { name: 'Claude asks to use DeskDB for you.' })).toBeTruthy()
    expect(screen.getByTestId('identified-by').textContent).toBe(
      'Identified by cdn-attacker.example',
    )
    expect(screen.queryByText('https://claude.ai')).toBeNull()
    expect(screen.queryByText(/Home page/)).toBeNull()
  })

  it('warns about a document host that can look like another one', () => {
    setup({ metadataUrl: 'https://xn--clude-6ve.ai/client.json' })
    renderPage()
    expect(screen.getByTestId('identified-by').textContent).toBe('Identified by xn--clude-6ve.ai')
    expect(screen.getByRole('note').textContent).toMatch(/look like other letters/)
  })

  it('says when the app registered itself, and does not take its name for granted', () => {
    setup({ registration: 'dynamic' })
    renderPage()
    expect(
      screen.getByRole('heading', {
        name: 'An app that calls itself “Claude” asks to use DeskDB for you.',
      }),
    ).toBeTruthy()
    expect(screen.getByTestId('identified-by').textContent).toBe('Registered itself, not verified')
    expect(screen.getByText(/registered itself with DeskDB/)).toBeTruthy()
    expect(screen.queryByText('https://claude.ai')).toBeNull()
  })

  it('shows a long host in full and in a wrapping element', () => {
    const host = `${'a'.repeat(60)}.${'b'.repeat(60)}.example.com:8443`
    setup({ host })
    renderPage()
    const shown = screen.getByTestId('redirect-host')
    expect(shown.textContent).toBe(host)
    expect(shown.className).toContain('break-all')
  })

  it('warns about a host that can look like another one, and still shows all of it', () => {
    setup({ host: 'clаude.ai' }) // Cyrillic a
    renderPage()
    expect(screen.getByTestId('redirect-host').textContent).toBe('clаude.ai')
    expect(screen.getByRole('note').textContent).toMatch(/look like other letters/)
  })

  it('has no warning for a plain host', () => {
    setup()
    renderPage()
    expect(screen.queryByRole('note')).toBeNull()
  })

  it('starts with no base chosen, read only and 30 days', () => {
    setup()
    renderPage()
    expect(box('CRM').checked).toBe(false)
    expect(box('Inventory').checked).toBe(false)
    expect(box('Read (always on)').checked).toBe(true)
    expect(box('Read (always on)').disabled).toBe(true)
    expect(box('Add and change records').checked).toBe(false)
    expect((screen.getByLabelText('The connection lasts') as HTMLSelectElement).value).toBe('30')
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    expect(screen.getByRole('alert').textContent).toMatch(/at least one base/)
    expect(approve).not.toHaveBeenCalled()
  })

  it('preselects the only base the person has', () => {
    setup({ bases: [{ id: 'b-1', name: 'CRM' }] })
    renderPage()
    expect(box('CRM').checked).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    expect(approve).toHaveBeenCalledWith(
      {
        grants: [{ workspaceId: 'ws-1', baseIds: ['b-1'], capabilities: ['read'] }],
        expiresInDays: 30,
      },
      expect.anything(),
    )
  })

  it('approves what was ticked and follows the address the server gave', () => {
    setup()
    renderPage()
    fireEvent.click(box('Inventory'))
    fireEvent.click(box('Add and change records'))
    fireEvent.change(screen.getByLabelText('The connection lasts'), { target: { value: '365' } })
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    expect(approve).toHaveBeenCalledTimes(1)
    const [body, handlers] = approve.mock.calls[0] as [unknown, { onSuccess: (d: unknown) => void }]
    expect(body).toEqual({
      grants: [{ workspaceId: 'ws-1', baseIds: ['b-2'], capabilities: ['read', 'records'] }],
      expiresInDays: 365,
    })
    handlers.onSuccess({ redirectTo: 'https://claude.ai/cb?code=x' })
    expect(leaveFor).toHaveBeenCalledWith('https://claude.ai/cb?code=x')
  })

  it('never follows an address that is not safe', () => {
    setup({ bases: [{ id: 'b-1', name: 'CRM' }] })
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    const [, handlers] = approve.mock.calls[0] as [unknown, { onSuccess: (d: unknown) => void }]
    act(() => handlers.onSuccess({ redirectTo: 'javascript:alert(1)' }))
    expect(leaveFor).not.toHaveBeenCalled()
    expect(screen.getByRole('alert')).toBeTruthy()
  })

  it('offers only what the app asked for, and the rest behind More', () => {
    setup({ asked: ['read'] })
    renderPage()
    expect(screen.queryByLabelText('Add and change records')).toBeNull()
    expect(screen.queryByText('More')).toBeNull()
  })

  it('puts schema and delete behind More when asked for', () => {
    setup({ asked: ['read', 'schema', 'delete'], bases: [{ id: 'b-1', name: 'CRM' }] })
    renderPage()
    expect(screen.getByText('More')).toBeTruthy()
    fireEvent.click(box('Change tables and fields'))
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    expect(approve.mock.calls[0]?.[0].grants[0].capabilities).toEqual(['read', 'schema'])
  })

  it('offers personal data only to a person who may see it, with the provider hint', () => {
    setup({ asked: ['read', 'personal'], role: 'editor' })
    const { unmount } = renderPage()
    expect(screen.queryByLabelText('See personal data')).toBeNull()
    unmount()

    setup({ asked: ['read', 'personal'], role: 'admin', bases: [{ id: 'b-1', name: 'CRM' }] })
    renderPage()
    expect(box('See personal data').checked).toBe(false)
    expect(screen.getByText(/servers of the AI provider/)).toBeTruthy()
    fireEvent.click(box('See personal data'))
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    expect(approve.mock.calls[0]?.[0].grants[0].capabilities).toEqual(['read', 'personal'])
  })

  it('offers personal data to an editor who was given the permission', () => {
    setup({
      asked: ['read', 'personal'],
      role: 'editor',
      personalData: true,
      bases: [{ id: 'b-1', name: 'CRM' }],
    })
    renderPage()
    expect(box('See personal data').checked).toBe(false)
  })

  it('asks to confirm the sign-in when approving needs it, then approves again', () => {
    setup({ asked: ['read'], role: 'owner', bases: [{ id: 'b-1', name: 'CRM' }] })
    approve.mockImplementationOnce((_body, opts: { onError: (e: unknown) => void }) =>
      opts.onError(
        new ApiError(403, 'Confirm', [], '', 'urn:deskdb:problem:reauthentication-required'),
      ),
    )
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    expect(screen.queryByRole('alert')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Confirm it is you' }))
    expect(approve).toHaveBeenCalledTimes(2)
  })

  it('does not offer personal data that the app did not ask for', () => {
    setup({ asked: ['read', 'records'], role: 'owner' })
    renderPage()
    expect(screen.queryByLabelText('See personal data')).toBeNull()
  })

  it('sends only the workspaces with chosen bases, personal data only where permitted', () => {
    setup({ asked: ['read', 'personal'], role: 'admin', workspaces: 2 })
    vi.mocked(useBasesOfWorkspaces).mockReturnValue([
      { data: [{ id: 'b-1', name: 'CRM' }], isPending: false },
      { data: [{ id: 'b-9', name: 'Plan' }], isPending: false },
    ] as never)
    renderPage()
    fireEvent.click(box('CRM'))
    fireEvent.click(box('See personal data'))
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    expect(approve.mock.calls[0]?.[0].grants).toEqual([
      { workspaceId: 'ws-1', baseIds: ['b-1'], capabilities: ['read', 'personal'] },
    ])
  })

  it('denies with a click and follows the address', () => {
    setup()
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: 'Deny' }))
    expect(deny).toHaveBeenCalledTimes(1)
    const handlers = deny.mock.calls[0]?.[1] as { onSuccess: (d: unknown) => void }
    handlers.onSuccess({ redirectTo: 'https://claude.ai/cb?error=access_denied' })
    expect(leaveFor).toHaveBeenCalledWith('https://claude.ai/cb?error=access_denied')
  })

  it('does nothing until a button is clicked', () => {
    setup()
    renderPage()
    expect(approve).not.toHaveBeenCalled()
    expect(deny).not.toHaveBeenCalled()
    expect(leaveFor).not.toHaveBeenCalled()
  })

  it('shows a plain page with the way back for an expired or unknown request', () => {
    setup({ request: { isPending: false, error: new ApiError(404, 'gone'), data: undefined } })
    renderPage()
    expect(screen.getByRole('heading', { name: 'This request is no longer valid' })).toBeTruthy()
    expect(screen.getByRole('link', { name: 'Open DeskDB' }).getAttribute('href')).toBe('/')
    expect(screen.queryByRole('button', { name: 'Approve' })).toBeNull()
    expect(leaveFor).not.toHaveBeenCalled()
  })

  it('shows the same page when the address holds no request', () => {
    setup()
    renderPage('')
    expect(screen.getByRole('heading', { name: 'This request is no longer valid' })).toBeTruthy()
  })

  it('refuses to be shown inside another page', () => {
    setup()
    const real = Object.getOwnPropertyDescriptor(window, 'top')
    Object.defineProperty(window, 'top', { configurable: true, value: {} })
    try {
      renderPage()
      expect(screen.getByRole('alert').textContent).toMatch(/cannot be shown inside another page/)
      expect(screen.queryByRole('button', { name: 'Approve' })).toBeNull()
    } finally {
      if (real) Object.defineProperty(window, 'top', real)
    }
  })
})
