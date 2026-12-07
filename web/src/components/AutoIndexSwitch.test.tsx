import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useAutoIndex, useSetAutoIndex } from '../lib/api/autoIndex'
import { I18nProvider } from '../lib/i18n'
import { AutoIndexSwitch } from './AutoIndexSwitch'

vi.mock('../lib/api/autoIndex', () => ({ useAutoIndex: vi.fn(), useSetAutoIndex: vi.fn() }))

const mutate = vi.fn()

function setup(enabled: boolean | null, canChange = true) {
  vi.mocked(useAutoIndex).mockReturnValue({
    data: { enabled, instance: true, effective: enabled ?? true },
  } as never)
  vi.mocked(useSetAutoIndex).mockReturnValue({ mutate, isPending: false, error: null } as never)
  render(
    <I18nProvider>
      <AutoIndexSwitch baseId="b1" canChange={canChange} />
    </I18nProvider>,
  )
}

describe('AutoIndexSwitch', () => {
  beforeEach(() => mutate.mockReset())

  it('follows the instance until someone chooses', () => {
    setup(null)
    const select = screen.getByLabelText('Automatic indexes') as HTMLSelectElement
    expect(select.value).toBe('instance')
    fireEvent.change(select, { target: { value: 'off' } })
    expect(mutate).toHaveBeenCalledWith(false)
    fireEvent.change(select, { target: { value: 'instance' } })
    expect(mutate).toHaveBeenLastCalledWith(null)
  })

  it('is read-only without the schema right', () => {
    setup(true, false)
    const select = screen.getByLabelText('Automatic indexes') as HTMLSelectElement
    expect(select.value).toBe('on')
    expect(select.disabled).toBe(true)
  })
})
