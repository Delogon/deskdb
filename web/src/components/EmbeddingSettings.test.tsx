import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  useChangeFieldEmbedding,
  useFieldEmbedding,
  useFieldEmbeddingEstimate,
} from '../lib/api/embeddings'
import type { EmbeddingEstimate, EmbeddingStatus } from '../lib/api/generated'
import { I18nProvider } from '../lib/i18n'
import { EmbeddingSettings } from './EmbeddingSettings'

vi.mock('../lib/api/embeddings', () => ({
  useFieldEmbedding: vi.fn(),
  useFieldEmbeddingEstimate: vi.fn(),
  useChangeFieldEmbedding: vi.fn(),
}))

const mutate = vi.fn()

function status(extra: Partial<EmbeddingStatus>): EmbeddingStatus {
  return {
    available: true,
    charsSent: 0,
    enabled: false,
    fieldId: 'f-1',
    personal: false,
    personalAllowed: false,
    recordsDone: 0,
    recordsTotal: 0,
    redaction: true,
    ...extra,
  }
}

function estimate(extra: Partial<EmbeddingEstimate>): EmbeddingEstimate {
  return {
    ...status({}),
    budgetTokens: 1000000,
    characters: 12000,
    counted: true,
    maxChars: 8000,
    records: 30,
    sends: ['the text of the field "Description"'],
    tokens: 3000,
    usedTokens: 0,
    cost: 0.00006,
    ...extra,
  }
}

function setup(st: EmbeddingStatus, est?: EmbeddingEstimate, type = 'longText') {
  vi.mocked(useFieldEmbedding).mockReturnValue({ data: st } as never)
  vi.mocked(useFieldEmbeddingEstimate).mockReturnValue({ data: est, isPending: !est } as never)
  vi.mocked(useChangeFieldEmbedding).mockReturnValue({ mutate, isPending: false } as never)
  return render(
    <I18nProvider>
      <EmbeddingSettings fieldId="f-1" fieldType={type} />
    </I18nProvider>,
  )
}

describe('EmbeddingSettings', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    mutate.mockReset()
  })

  it('is not shown for a field that is not text', () => {
    const { container } = setup(status({}), undefined, 'number')
    expect(container.textContent).toBe('')
  })

  it('says what is missing', () => {
    setup(status({ available: false, missing: 'extension', missingText: 'pgvector is missing' }))
    expect(screen.getByText('pgvector is missing')).toBeTruthy()
    expect(screen.queryByRole('button')).toBeNull()
  })

  it('shows the consent text and the estimate before switching on', () => {
    setup(status({}), estimate({}))
    fireEvent.click(screen.getByRole('button', { name: /Make searchable by meaning/ }))
    expect(screen.getByText('the text of the field "Description"')).toBeTruthy()
    expect(screen.getByText(/About 30 records with 12,000 characters/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Send and make searchable' }))
    expect(mutate).toHaveBeenCalledWith(
      { kind: 'enable', personalConfirmed: false },
      expect.anything(),
    )
  })

  it('asks for the personal data confirmation only when the workspace allows it', () => {
    setup(status({}), estimate({ personal: true, personalAllowed: true }))
    fireEvent.click(screen.getByRole('button', { name: /Make searchable by meaning/ }))
    const send = screen.getByRole('button', {
      name: 'Send and make searchable',
    }) as HTMLButtonElement
    expect(send.disabled).toBe(true)
    fireEvent.click(screen.getByRole('checkbox'))
    expect(send.disabled).toBe(false)
  })

  it('refuses a personal field when the workspace does not allow it', () => {
    setup(status({}), estimate({ personal: true, personalAllowed: false }))
    fireEvent.click(screen.getByRole('button', { name: /Make searchable by meaning/ }))
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(
      (screen.getByRole('button', { name: 'Send and make searchable' }) as HTMLButtonElement)
        .disabled,
    ).toBe(true)
  })

  it('shows progress, pauses and offers to embed again after a model change', () => {
    setup(
      status({
        enabled: true,
        state: 'backfilling',
        recordsDone: 64,
        recordsTotal: 200,
        model: 'old-model',
        currentModel: 'new-model',
      }),
    )
    expect(screen.getByText('Making vectors: 64 of 200 records.')).toBeTruthy()
    expect(screen.getByRole('button', { name: /Embed again/ })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Pause' }))
    expect(mutate).toHaveBeenCalledWith({ kind: 'pause' })
  })

  it('says why it is paused and resumes', () => {
    setup(status({ enabled: true, state: 'paused', pausedReason: 'budget' }))
    expect(screen.getByText(/AI budget is used up/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    expect(mutate).toHaveBeenCalledWith({ kind: 'resume' })
  })
})
