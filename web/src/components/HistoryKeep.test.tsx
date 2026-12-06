import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useHistoryKeep, useSetHistoryKeep } from '../lib/api/largeTable'
import { I18nProvider } from '../lib/i18n'
import { HistoryKeep } from './HistoryKeep'

vi.mock('../lib/api/largeTable', () => ({ useHistoryKeep: vi.fn(), useSetHistoryKeep: vi.fn() }))

const mutate = vi.fn()

function setup(
  data: { days: number | null; instanceDays: number; oldest?: string | null },
  canChange = true,
) {
  vi.mocked(useHistoryKeep).mockReturnValue({
    data: { effective: data.days ?? data.instanceDays, oldest: null, ...data },
  } as never)
  vi.mocked(useSetHistoryKeep).mockReturnValue({ mutate, isPending: false, error: null } as never)
  return render(
    <I18nProvider>
      <HistoryKeep baseId="b" tableId="t" canChange={canChange} />
    </I18nProvider>,
  )
}

describe('HistoryKeep', () => {
  beforeEach(() => mutate.mockReset())

  it('says how long history is kept and that undo ends with it', () => {
    setup({ days: 30, instanceDays: 365 })
    expect(screen.getByText(/kept for 30 days/)).toBeTruthy()
    expect(
      screen.getByText(/Undo and the record history of this table end where its history ends/),
    ).toBeTruthy()
  })

  it('follows the instance when the table has no setting of its own', () => {
    setup({ days: null, instanceDays: 0 })
    expect(screen.getByText(/kept without a limit/)).toBeTruthy()
  })

  it('saves a number of days', () => {
    setup({ days: null, instanceDays: 365 })
    fireEvent.click(screen.getByRole('button', { name: 'Change' }))
    fireEvent.change(screen.getByLabelText('Keep for (days)'), { target: { value: '45' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(mutate).toHaveBeenCalledWith(45, expect.anything())
  })

  it('offers no change to someone without the right', () => {
    setup({ days: 30, instanceDays: 365 }, false)
    expect(screen.queryByRole('button', { name: 'Change' })).toBeNull()
  })
})
