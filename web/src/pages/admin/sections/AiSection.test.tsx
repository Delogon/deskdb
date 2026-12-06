import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useAdminAi, useTestAdminAi, useUpdateAdminAi } from '../../../lib/api/adminAi'
import { I18nProvider } from '../../../lib/i18n'
import { AiSection } from './AiSection'

vi.mock('../../../lib/api/adminAi', () => ({
  useAdminAi: vi.fn(),
  useUpdateAdminAi: vi.fn(),
  useTestAdminAi: vi.fn(),
}))

const ok = (data: unknown) => ({ data, isPending: false, error: null }) as never
const mutation = (mutate: unknown, data?: unknown) =>
  ({ mutate, data, isPending: false, error: null }) as never

const settings = {
  endpoint: 'http://127.0.0.1:11434/v1',
  model: 'llama3.1',
  embeddingModel: '',
  monthlyTokenBudget: 0,
  redact: true,
  keySet: true,
  canStoreKey: true,
  host: '127.0.0.1',
  hostPrivate: true,
  privateConfirmed: false,
  configured: true,
}

describe('AiSection', () => {
  const save = vi.fn()
  const runTest = vi.fn()
  beforeEach(() => {
    save.mockReset()
    runTest.mockReset()
    vi.mocked(useUpdateAdminAi).mockReturnValue(mutation(save))
    vi.mocked(useTestAdminAi).mockReturnValue(mutation(runTest))
    vi.mocked(useAdminAi).mockReturnValue(ok(settings))
  })

  it('sends a key only when one is typed and never shows the stored one', () => {
    render(
      <I18nProvider>
        <AiSection />
      </I18nProvider>,
    )
    expect(screen.queryByDisplayValue('sk-')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(save.mock.calls[0]?.[0]).toEqual({
      endpoint: 'http://127.0.0.1:11434/v1',
      model: 'llama3.1',
      embeddingModel: '',
      monthlyTokenBudget: 0,
      redact: true,
      confirmPrivateHost: false,
    })
    fireEvent.change(screen.getByLabelText('API key'), { target: { value: 'sk-new' } })
    fireEvent.click(screen.getByLabelText(/I confirm that DeskDB may send prompts/))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(save.mock.calls[1]?.[0].apiKey).toBe('sk-new')
    expect(save.mock.calls[1]?.[0].confirmPrivateHost).toBe(true)
  })

  it('removes the stored key on request', () => {
    render(
      <I18nProvider>
        <AiSection />
      </I18nProvider>,
    )
    fireEvent.click(screen.getByLabelText('Remove the stored key'))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(save.mock.calls[0]?.[0].apiKey).toBe('')
  })

  it('tests the connection and reports the answer', () => {
    vi.mocked(useTestAdminAi).mockReturnValue(
      mutation(runTest, { ok: false, error: 'The AI provider rejected the API key', latencyMs: 5 }),
    )
    render(
      <I18nProvider>
        <AiSection />
      </I18nProvider>,
    )
    fireEvent.click(screen.getByRole('button', { name: 'Test connection' }))
    expect(runTest).toHaveBeenCalled()
    expect(screen.getByRole('status').textContent).toContain('rejected the API key')
  })
})
