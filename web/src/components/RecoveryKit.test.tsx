import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useConfirmRecoveryKit, useShowRecoveryKit } from '../lib/api/adminKit'
import { I18nProvider } from '../lib/i18n'
import { RecoveryKit } from './RecoveryKit'

vi.mock('../lib/api/adminKit', () => ({
  useShowRecoveryKit: vi.fn(),
  useConfirmRecoveryKit: vi.fn(),
}))

const show = vi.fn()
const confirm = vi.fn()
const KIT =
  'DeskDB recovery kit\nSecret key: abc\nRecovery key: deskdb-rk1-xyz\nCheck code: ABCD-EFGH\n'

function renderKit(onConfirmed = vi.fn()) {
  vi.mocked(useShowRecoveryKit).mockReturnValue({
    mutate: show,
    data: { text: KIT },
    error: null,
  } as never)
  vi.mocked(useConfirmRecoveryKit).mockReturnValue({
    mutateAsync: confirm,
    isPending: false,
    error: null,
  } as never)
  render(
    <I18nProvider>
      <RecoveryKit onConfirmed={onConfirmed} />
    </I18nProvider>,
  )
  return onConfirmed
}

describe('RecoveryKit', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    show.mockReset()
    confirm.mockReset()
  })

  it('fetches the kit once, shows it, and offers a file and a printable page', () => {
    renderKit()
    expect(show).toHaveBeenCalledTimes(1)
    expect((screen.getByLabelText('Recovery kit') as HTMLTextAreaElement).value).toContain(
      'deskdb-rk1-xyz',
    )
    expect(screen.getByRole('button', { name: 'Download the kit' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Print the kit' })).toBeTruthy()
  })

  it('confirms only through the check code and then reports it', async () => {
    confirm.mockResolvedValue({ confirmed: true })
    const done = renderKit()
    expect(done).not.toHaveBeenCalled()
    fireEvent.change(screen.getByLabelText('Check code from the kit'), {
      target: { value: ' abcd-efgh ' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'I saved the kit' }))
    await waitFor(() => expect(done).toHaveBeenCalledTimes(1))
    expect(confirm).toHaveBeenCalledWith('abcd-efgh')
  })

  it('stays on the step when the code is refused', async () => {
    confirm.mockRejectedValue(new Error('no'))
    const done = renderKit()
    fireEvent.change(screen.getByLabelText('Check code from the kit'), { target: { value: 'x' } })
    fireEvent.click(screen.getByRole('button', { name: 'I saved the kit' }))
    await waitFor(() => expect(confirm).toHaveBeenCalled())
    expect(done).not.toHaveBeenCalled()
  })
})
