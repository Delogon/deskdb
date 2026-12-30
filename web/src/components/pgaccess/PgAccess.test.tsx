import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { useState } from 'react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  createPgConnection,
  getPostgresCa,
  listPgConnections,
  type PgConnections,
  rotatePgConnection,
} from '../../lib/api/generated'
import { I18nProvider } from '../../lib/i18n'
import { ToastProvider } from '../Toast'
import { PgAccessDialog } from './PgAccessDialog'
import { snippetsFor } from './snippets'

vi.mock('../../lib/api/generated', () => ({
  listPgConnections: vi.fn(),
  createPgConnection: vi.fn(),
  rotatePgConnection: vi.fn(),
  revokePgConnection: vi.fn(),
  describePgConnection: vi.fn(),
  getPostgresCa: vi.fn(),
}))
vi.mock('../../lib/api/queries', () => ({
  useSession: () => ({ session: { user: { id: 'me' } } }),
}))

const ok = (data: unknown) =>
  Promise.resolve({ data, response: new Response(null, { status: 200 }) }) as never

const PASSWORD = 'pw-shown-once'
const connection = {
  id: 'c1',
  baseId: 'b1',
  name: 'Monthly report',
  userId: 'me',
  userName: 'Ada',
  role: 'deskdb_c_x',
  schema: 'c_x',
  state: 'active',
  personalData: false,
  createdAt: '2026-01-01T00:00:00Z',
} as const

function list(data: Partial<PgConnections>) {
  vi.mocked(listPgConnections).mockImplementation(() =>
    ok({
      available: true,
      mayIncludePersonalData: false,
      seesAll: false,
      publicHost: 'db.example.org',
      connections: [],
      ...data,
    }),
  )
}

function Harness() {
  const [open, setOpen] = useState(true)
  return (
    <>
      <button type="button" onClick={() => setOpen(true)}>
        reopen
      </button>
      <PgAccessDialog open={open} onClose={() => setOpen(false)} baseId="b1" baseName="HR" />
    </>
  )
}

function wrap() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={client}>
      <I18nProvider>
        <ToastProvider>
          <Harness />
        </ToastProvider>
      </I18nProvider>
    </QueryClientProvider>,
  )
  return client
}

beforeAll(() => {
  // jsdom has no modal dialogs.
  HTMLDialogElement.prototype.showModal ??= function showModal(this: HTMLDialogElement) {
    this.open = true
  }
  HTMLDialogElement.prototype.close = function close(this: HTMLDialogElement) {
    this.open = false
    this.dispatchEvent(new Event('close'))
  }
})

beforeEach(() => {
  localStorage.setItem('deskdb_locale', 'en')
  vi.mocked(getPostgresCa).mockImplementation(() => ok('-----BEGIN CERTIFICATE-----'))
})

describe('the password of a read connection', () => {
  it('is shown once: it is gone after closing, also from the cache', async () => {
    list({})
    vi.mocked(createPgConnection).mockImplementation(() =>
      ok({
        connection,
        password: PASSWORD,
        url: `postgresql://deskdb_c_x:${PASSWORD}@db.example.org:5432/deskdb?sslmode=verify-full`,
      }),
    )
    const client = wrap()
    fireEvent.change(await screen.findByLabelText('Name'), { target: { value: 'Report' } })
    fireEvent.click(screen.getByRole('button', { name: 'Create connection' }))
    expect(await screen.findByText(PASSWORD)).toBeTruthy()
    // Escape would lose it: the dialog takes no request to close while it shows.
    await waitFor(() => expect(screen.getByRole('dialog').getAttribute('closedby')).toBe('none'))
    expect(fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' })).toBe(false)
    expect(await screen.findByRole('button', { name: 'Download CA certificate' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Python (psycopg)' }))
    expect(screen.getByText(/psycopg\.connect/)).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    fireEvent.click(screen.getByRole('button', { name: 'reopen' }))
    expect(await screen.findByRole('button', { name: 'Create connection' })).toBeTruthy()
    expect(document.body.textContent).not.toContain(PASSWORD)
    await waitFor(() =>
      expect(
        JSON.stringify(
          client
            .getMutationCache()
            .getAll()
            .map((m) => m.state.data),
        ),
      ).not.toContain(PASSWORD),
    )
  })

  it('asks for a recent sign-in before a new password', async () => {
    list({ connections: [{ ...connection }] })
    vi.mocked(rotatePgConnection).mockImplementation(
      () =>
        Promise.resolve({
          error: {
            status: 403,
            type: 'urn:deskdb:problem:reauthentication-required',
            detail: 'Confirm it.',
          },
          response: new Response(null, { status: 403 }),
        }) as never,
    )
    wrap()
    fireEvent.click(await screen.findByRole('button', { name: 'New password' }))
    expect(rotatePgConnection).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Yes, continue' }))
    await waitFor(() => expect(rotatePgConnection).toHaveBeenCalled())
    expect(await screen.findByText('Confirm it is you')).toBeTruthy()
  })
})

describe('when Postgres access is not available', () => {
  it.each([
    ['off', /switched off on this instance/],
    ['single_role', /uses one database role/],
    ['no_createrole', /may not create roles/],
    ['no_maintain', /maintenance process is not running/],
  ] as const)('says why (%s) and links to the docs', async (reason, text) => {
    list({ available: false, unavailableReason: reason })
    wrap()
    expect(await screen.findByText(text)).toBeTruthy()
    expect(screen.getByRole('link', { name: 'How to set it up' }).getAttribute('href')).toContain(
      'docs/POSTGRES.md',
    )
    expect(screen.queryByRole('button', { name: 'Create connection' })).toBeNull()
  })

  it('still lists the connections that exist, without a new password', async () => {
    list({ available: false, unavailableReason: 'off', connections: [{ ...connection }] })
    wrap()
    expect(await screen.findByText('Monthly report')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Revoke' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'New password' })).toBeNull()
  })

  it('shows a connection that is being updated', async () => {
    list({ connections: [{ ...connection, updating: true }] })
    wrap()
    expect(await screen.findByText('Being updated')).toBeTruthy()
  })
})

describe('the examples', () => {
  const url = 'postgresql://u:p%27w@db.example.org:6543/deskdb?sslmode=verify-full'
  it('check the server against the CA when there is one', () => {
    const [psql, , , node] = snippetsFor(url, true)
    expect(psql?.code).toContain('sslrootcert=deskdb-ca.crt')
    expect(node?.code).toContain('ca: readFileSync("deskdb-ca.crt", \'utf8\')')
    expect(node?.code).toContain('password: "p\'w"')
    expect(node?.code).toContain('port: 6543')
  })
  it('leave the CA out without one', () => {
    const [psql, , , node] = snippetsFor(url, false)
    expect(psql?.code).not.toContain('sslrootcert')
    expect(node?.code).toContain('ssl: true')
  })
})
