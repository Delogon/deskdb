import { act, render, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, unwrap } from '../lib/api/errors'
import { I18nProvider } from '../lib/i18n'
import { noteWritable, READ_ONLY_PROBLEM } from '../lib/readOnly'
import { ReadOnlyBanner } from './ReadOnlyBanner'

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children, params, ...rest }: { children: ReactNode; params?: { section: string } }) => (
    <a href={`/admin/${params?.section}`} {...(rest as object)}>
      {children}
    </a>
  ),
}))

function show(isAdmin: boolean, locale = 'en') {
  localStorage.setItem('deskdb_locale', locale)
  return render(
    <I18nProvider>
      <ReadOnlyBanner isAdmin={isAdmin} />
    </I18nProvider>,
  )
}

const refused = () =>
  Promise.resolve({
    error: {
      type: READ_ONLY_PROBLEM,
      title: 'Service Unavailable',
      status: 503,
      detail: 'The server is almost out of disk space.',
    },
    response: new Response(null, { status: 503 }),
    request: new Request('http://x/api/v1/tables', { method: 'POST' }),
  })

describe('ReadOnlyBanner', () => {
  beforeEach(() => act(() => noteWritable()))

  it('is hidden until the server refuses a change as read-only', async () => {
    show(false)
    expect(screen.queryByRole('alert')).toBeNull()
    await act(async () => {
      await unwrap(refused()).catch((e) => e)
    })
    expect(screen.getByRole('alert').textContent).toContain('read-only')
    expect(screen.queryByRole('link')).toBeNull()
  })

  it('links admins to the disk section and speaks German', async () => {
    show(true, 'de')
    await act(async () => {
      await unwrap(refused()).catch((e) => e)
    })
    expect(await screen.findByText(/schreibgeschützt/)).toBeTruthy()
    expect(screen.getByRole('link').getAttribute('href')).toBe('/admin/disk')
  })

  it('goes away when a change works again', async () => {
    show(false)
    await act(async () => {
      await unwrap(refused()).catch((e) => e)
    })
    expect(screen.getByRole('alert')).toBeTruthy()
    await act(async () => {
      await unwrap(
        Promise.resolve({
          data: { ok: true },
          response: new Response('{}', { status: 200 }),
          request: new Request('http://x/api/v1/tables', { method: 'POST' }),
        }),
      )
    })
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('does not treat other 503s as read-only mode', async () => {
    show(false)
    const other = await unwrap(
      Promise.resolve({
        error: { title: 'x', status: 503, detail: 'busy' },
        response: new Response(null, { status: 503 }),
        request: new Request('http://x/api/v1/tables', { method: 'POST' }),
      }),
    ).catch((e) => e)
    expect(other).toBeInstanceOf(ApiError)
    expect(screen.queryByRole('alert')).toBeNull()
  })
})
