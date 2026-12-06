import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useSetSqlAccess, useSetSqlPersonalData, useSqlAccess } from '../lib/api/sqlAccess'
import { I18nProvider } from '../lib/i18n'
import { SqlAccessPanel } from './SqlAccess'

vi.mock('../lib/api/sqlAccess', () => ({
  useSqlAccess: vi.fn(),
  useSetSqlAccess: vi.fn(),
  useSetSqlPersonalData: vi.fn(),
}))

const mutate = vi.fn()
const mutatePersonal = vi.fn()

function state(data: Record<string, unknown>) {
  vi.mocked(useSqlAccess).mockReturnValue({
    data: { enabled: false, available: true, schema: 'sql_abc', ...data },
    isPending: false,
    error: null,
  } as unknown as ReturnType<typeof useSqlAccess>)
}

function wrap() {
  return render(
    <I18nProvider>
      <SqlAccessPanel baseId="base-1" open />
    </I18nProvider>,
  )
}

describe('SQL access panel', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    mutate.mockReset()
    vi.mocked(useSetSqlAccess).mockReturnValue({
      mutate,
      isPending: false,
      error: null,
    } as unknown as ReturnType<typeof useSetSqlAccess>)
    mutatePersonal.mockReset()
    vi.mocked(useSetSqlPersonalData).mockReturnValue({
      mutate: mutatePersonal,
      isPending: false,
      error: null,
    } as unknown as ReturnType<typeof useSetSqlPersonalData>)
  })

  it('offers personal data in SQL only on an open base, unticked by default', () => {
    state({})
    const { unmount } = wrap()
    expect(screen.queryByLabelText('Include personal data in SQL')).toBeNull()
    unmount()
    state({ enabled: true, personalData: false })
    wrap()
    const box = screen.getByLabelText('Include personal data in SQL') as HTMLInputElement
    expect(box.checked).toBe(false)
    fireEvent.click(box)
    expect(mutatePersonal).toHaveBeenCalledWith({ enabled: true, personalData: true })
  })

  it('says what an agent can still see and opens the base', () => {
    state({})
    wrap()
    expect(screen.getByText(/catalog/)).toBeTruthy()
    expect(screen.getByText('Closed to SQL.')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Open to SQL' }))
    expect(mutate).toHaveBeenCalledWith(true)
  })

  it('closes an open base and names its schema', () => {
    state({ enabled: true })
    wrap()
    expect(screen.getByText(/sql_abc/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Close to SQL' }))
    expect(mutate).toHaveBeenCalledWith(false)
  })

  it('cannot open a base while the instance offers no SQL, but says why', () => {
    state({ available: false, unavailableReason: 'SQL access is not set up on this instance.' })
    wrap()
    expect(screen.getByText('SQL access is not set up on this instance.')).toBeTruthy()
    const open = screen.getByRole('button', { name: 'Open to SQL' }) as HTMLButtonElement
    expect(open.disabled).toBe(true)
  })
})
