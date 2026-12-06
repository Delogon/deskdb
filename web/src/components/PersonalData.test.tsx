import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  useChangeFieldPersonal,
  useChangeMemberPersonal,
  usePersonalDistinct,
  usePersonalFieldState,
  usePersonalImpact,
} from '../lib/api/personalData'
import { I18nProvider } from '../lib/i18n'
import { PersonalDataField } from './PersonalDataField'
import { PersonalDataSwitch } from './PersonalDataSwitch'
import { PersonalHiddenNotice } from './PersonalHiddenNotice'
import { ToastProvider } from './Toast'

vi.mock('../lib/api/personalData', () => ({
  useChangeFieldPersonal: vi.fn(),
  useChangeMemberPersonal: vi.fn(),
  usePersonalDistinct: vi.fn(),
  usePersonalFieldState: vi.fn(),
  usePersonalImpact: vi.fn(),
}))

const mutate = vi.fn()

function wrap(node: React.ReactNode) {
  return render(
    <I18nProvider>
      <ToastProvider>{node}</ToastProvider>
    </I18nProvider>,
  )
}

function field(overrides: Record<string, unknown>) {
  vi.mocked(usePersonalFieldState).mockReturnValue({
    data: { baseId: 'base-1', field: { id: 'f-1', type: 'number', ...overrides } },
  } as unknown as ReturnType<typeof usePersonalFieldState>)
}

describe('personal data controls', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    mutate.mockReset()
    vi.mocked(useChangeMemberPersonal).mockReturnValue({
      mutate,
      isPending: false,
    } as unknown as ReturnType<typeof useChangeMemberPersonal>)
    vi.mocked(useChangeFieldPersonal).mockReturnValue({
      mutate,
      isPending: false,
      error: null,
    } as unknown as ReturnType<typeof useChangeFieldPersonal>)
    vi.mocked(usePersonalImpact).mockReturnValue({
      data: { membersWithout: 3 },
    } as unknown as ReturnType<typeof usePersonalImpact>)
  })

  it('switches the permission of a restricted member', () => {
    wrap(
      <PersonalDataSwitch
        workspaceId="ws-1"
        userId="u-2"
        name="Grace"
        memberRole="editor"
        allowed={false}
        canChange
      />,
    )
    const box = screen.getByLabelText('Grace may see personal data') as HTMLInputElement
    expect(box.checked).toBe(false)
    fireEvent.click(box)
    expect(mutate).toHaveBeenCalledWith({ userId: 'u-2', personalData: true }, expect.anything())
  })

  it('shows the permission of owners and admins as always on', () => {
    wrap(
      <PersonalDataSwitch
        workspaceId="ws-1"
        userId="u-1"
        name="Ada"
        memberRole="owner"
        allowed={false}
        canChange
      />,
    )
    const box = screen.getByLabelText('Ada may see personal data') as HTMLInputElement
    expect(box.checked).toBe(true)
    expect(box.disabled).toBe(true)
  })

  it('says how many members stop seeing a field before it is marked', () => {
    field({ personalData: false, personal: false, notPersonal: false })
    wrap(<PersonalDataField fieldId="f-1" tableId="t-1" />)
    expect(screen.getByText('3 members will stop seeing this field.')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Mark as personal data' }))
    expect(mutate).toHaveBeenCalledWith({ personalData: true }, expect.anything())
  })

  it('takes the mark off a marked field', () => {
    field({ personalData: true, personal: true, notPersonal: false })
    wrap(<PersonalDataField fieldId="f-1" tableId="t-1" />)
    fireEvent.click(screen.getByRole('button', { name: 'Remove the mark' }))
    expect(mutate).toHaveBeenCalledWith({ personalData: false }, expect.anything())
  })

  it('offers the reduced forms of a personal text field, with what each reveals', () => {
    vi.mocked(usePersonalDistinct).mockReturnValue({
      data: { distinctValues: 500, distinctLimit: 20 },
    } as unknown as ReturnType<typeof usePersonalDistinct>)
    field({ type: 'email', personalData: true, personal: true, personalHandling: 'hidden' })
    wrap(<PersonalDataField fieldId="f-1" tableId="t-1" />)
    expect(screen.getByText(/Hidden: the field does not appear/)).toBeTruthy()
    expect(screen.getByText(/Masked: they see that a value exists/)).toBeTruthy()
    fireEvent.click(screen.getByLabelText(/Pseudonym: they see a stable code/))
    expect(mutate).toHaveBeenCalledWith({ personalHandling: 'pseudonym' }, expect.anything())
    expect(screen.queryByText(/only 500 distinct values/)).toBeNull()
  })

  it('warns that few distinct values show the distribution under a pseudonym', () => {
    vi.mocked(usePersonalDistinct).mockReturnValue({
      data: { distinctValues: 4, distinctLimit: 20 },
    } as unknown as ReturnType<typeof usePersonalDistinct>)
    field({ type: 'text', personalData: true, personal: true, personalHandling: 'pseudonym' })
    wrap(<PersonalDataField fieldId="f-1" tableId="t-1" />)
    expect(screen.getByRole('alert').textContent).toContain('only 4 distinct values')
    expect(screen.getByText(/still personal data/)).toBeTruthy()
  })

  it('explains the formula way to a partial view under a mask', () => {
    vi.mocked(usePersonalDistinct).mockReturnValue({
      data: { distinctValues: 100, distinctLimit: 20 },
    } as unknown as ReturnType<typeof usePersonalDistinct>)
    field({ type: 'phone', personalData: true, personal: true, personalHandling: 'masked' })
    wrap(<PersonalDataField fieldId="f-1" tableId="t-1" />)
    expect(screen.getByText(/last four digits/)).toBeTruthy()
  })

  it('offers no reduced form for a number', () => {
    field({ type: 'number', personalData: true, personal: true, personalHandling: 'hidden' })
    wrap(<PersonalDataField fieldId="f-1" tableId="t-1" />)
    expect(screen.queryByText(/Masked:/)).toBeNull()
  })

  it('asks for a confirmation before a computed result is marked as not personal', () => {
    field({ type: 'formula', personalData: false, personal: true, notPersonal: false })
    wrap(<PersonalDataField fieldId="f-1" tableId="t-1" />)
    fireEvent.click(screen.getByRole('button', { name: 'This result is not personal data' }))
    expect(mutate).not.toHaveBeenCalled()
    expect(screen.getByText(/Everyone who can open the table will see it/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Show the result' }))
    expect(mutate).toHaveBeenCalledWith({ notPersonal: true }, expect.anything())
  })

  it('says how many fields with personal data are hidden', () => {
    const { rerender } = wrap(<PersonalHiddenNotice count={3} />)
    expect(screen.getByRole('status').textContent).toContain(
      '3 fields with personal data are hidden from you',
    )
    rerender(
      <I18nProvider>
        <ToastProvider>
          <PersonalHiddenNotice count={1} />
        </ToastProvider>
      </I18nProvider>,
    )
    expect(screen.getByRole('status').textContent).toContain(
      '1 field with personal data is hidden from you',
    )
    rerender(
      <I18nProvider>
        <ToastProvider>
          <PersonalHiddenNotice count={0} />
        </ToastProvider>
      </I18nProvider>,
    )
    expect(screen.queryByRole('status')).toBeNull()
  })
})
