import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  askForFilter,
  askForFormula,
  type FilterSuggestion,
  type SuggestionNotice,
  useAiNotice,
} from '../lib/api/aiSuggest'
import { ApiError } from '../lib/api/errors'
import type { Field, Filter } from '../lib/api/generated'
import { I18nProvider } from '../lib/i18n'
import { AiFormulaSuggest } from './AiFormulaSuggest'
import { GridFilters } from './GridFilters'

vi.mock('../lib/api/aiSuggest', async (original) => {
  const real = await original<typeof import('../lib/api/aiSuggest')>()
  return { ...real, useAiNotice: vi.fn(), askForFilter: vi.fn(), askForFormula: vi.fn() }
})

const notice: SuggestionNotice = {
  available: true,
  workspaceId: 'ws-1',
  model: 'test-model',
  sends: [
    'the names and types of the table’s fields',
    'no record values',
    'sent to ai.example.org',
  ],
}

const fields = [
  {
    id: 'f-status',
    name: 'Status',
    type: 'singleSelect',
    options: { options: [{ id: 'o-done', name: 'Done', color: '' }] },
    filterOperators: ['eq', 'neq'],
  },
  { id: 'f-priority', name: 'Priority', type: 'number', filterOperators: ['eq', 'gt'] },
] as unknown as Field[]

const suggestion: FilterSuggestion = {
  ok: true,
  repaired: false,
  explanation: 'Done tasks above priority 3.',
  filter: {
    operator: 'and',
    args: [
      { fieldId: 'f-status', operator: 'eq', value: 'o-done' },
      { fieldId: 'f-priority', operator: 'gt', value: 3 },
    ],
  },
}

function renderFilters(onChange = vi.fn<(filter: Filter | undefined) => void>()) {
  render(
    <I18nProvider>
      <GridFilters fields={fields} aiTableId="t-1" onChange={onChange} />
    </I18nProvider>,
  )
  return onChange
}

describe('filter from a sentence', () => {
  beforeEach(() => {
    localStorage.clear()
    vi.mocked(useAiNotice).mockReturnValue(notice)
    vi.mocked(askForFilter).mockReset()
    vi.mocked(askForFormula).mockReset()
  })

  it('is hidden while AI is not available', () => {
    vi.mocked(useAiNotice).mockReturnValue(null)
    renderFilters()
    expect(screen.queryByRole('button', { name: 'Describe what you want to see' })).toBeNull()
  })

  it('shows what is sent before the first use, once', () => {
    renderFilters()
    fireEvent.click(screen.getByRole('button', { name: 'Describe what you want to see' }))
    expect(screen.getByText('no record values')).toBeTruthy()
    expect(screen.queryByRole('textbox', { name: 'Describe what you want to see' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Understood, continue' }))
    expect(screen.getByRole('textbox', { name: 'Describe what you want to see' })).toBeTruthy()
    expect(localStorage.length).toBe(1)
  })

  it('shows the filter as chips and applies nothing until it is confirmed', async () => {
    localStorage.setItem('deskdb.ai.notice.ws-1', JSON.stringify(notice.sends))
    vi.mocked(askForFilter).mockResolvedValue(suggestion)
    const onChange = renderFilters()
    fireEvent.click(screen.getByRole('button', { name: 'Describe what you want to see' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'Describe what you want to see' }), {
      target: { value: 'done tasks with priority above 3' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Suggest' }))

    expect(await screen.findByText('Status Equals Done')).toBeTruthy()
    expect(screen.getByText('Priority Greater than 3')).toBeTruthy()
    expect(askForFilter).toHaveBeenCalledWith('t-1', 'done tasks with priority above 3')
    expect(onChange).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: 'Apply this filter' }))
    expect(onChange).toHaveBeenCalledTimes(1)
    expect(onChange.mock.calls[0]?.[0]).toEqual({
      operator: 'and',
      args: [
        { fieldId: 'f-status', operator: 'eq', value: 'o-done' },
        { fieldId: 'f-priority', operator: 'gt', value: 3 },
      ],
    })
  })

  it('discards a suggestion without applying it', async () => {
    localStorage.setItem('deskdb.ai.notice.ws-1', JSON.stringify(notice.sends))
    vi.mocked(askForFilter).mockResolvedValue(suggestion)
    const onChange = renderFilters()
    fireEvent.click(screen.getByRole('button', { name: 'Describe what you want to see' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'Describe what you want to see' }), {
      target: { value: 'x' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Suggest' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Discard' }))
    expect(screen.queryByText('Status Equals Done')).toBeNull()
    expect(onChange).not.toHaveBeenCalled()
  })

  it('shows a plain message and the raw answer when the model failed twice', async () => {
    localStorage.setItem('deskdb.ai.notice.ws-1', JSON.stringify(notice.sends))
    vi.mocked(askForFilter).mockResolvedValue({
      ok: false,
      repaired: false,
      message: 'The AI model did not give a filter that fits this table.',
      suggestion: '{"filter":"nonsense"}',
    })
    const onChange = renderFilters()
    fireEvent.click(screen.getByRole('button', { name: 'Describe what you want to see' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'Describe what you want to see' }), {
      target: { value: 'x' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Suggest' }))
    expect(await screen.findByText(/did not give a filter/)).toBeTruthy()
    expect(screen.getByText('{"filter":"nonsense"}')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Apply this filter' })).toBeNull()
    expect(onChange).not.toHaveBeenCalled()
  })

  it('says what the server refused with, such as a spent budget', async () => {
    localStorage.setItem('deskdb.ai.notice.ws-1', JSON.stringify(notice.sends))
    vi.mocked(askForFilter).mockRejectedValue(new ApiError(409, 'The AI budget is spent.'))
    renderFilters()
    fireEvent.click(screen.getByRole('button', { name: 'Describe what you want to see' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'Describe what you want to see' }), {
      target: { value: 'x' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Suggest' }))
    expect((await screen.findByRole('alert')).textContent).toBe('The AI budget is spent.')
  })
})

describe('formula from a description', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb.ai.notice.ws-1', JSON.stringify(notice.sends))
    vi.mocked(useAiNotice).mockReturnValue(notice)
  })

  it('puts the formula into the editor and explains it', async () => {
    vi.mocked(askForFormula).mockResolvedValue({
      ok: true,
      repaired: false,
      formula: '{Price} * 2',
      explanation: 'Doubles the price.',
    })
    const onFormula = vi.fn()
    render(
      <I18nProvider>
        <AiFormulaSuggest tableId="t-1" fieldId="f-1" onFormula={onFormula} />
      </I18nProvider>,
    )
    fireEvent.click(screen.getByRole('button', { name: 'Describe the calculation' }))
    fireEvent.change(screen.getByRole('textbox', { name: 'Describe the calculation' }), {
      target: { value: 'double the price' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Suggest' }))
    await waitFor(() => expect(onFormula).toHaveBeenCalledWith('{Price} * 2'))
    expect(askForFormula).toHaveBeenCalledWith('t-1', 'double the price', 'f-1')
    expect(screen.getByText('Doubles the price.')).toBeTruthy()
  })
})
