import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { I18nProvider } from '../lib/i18n'
import { PublicFormPage } from './PublicFormPage'

vi.mock('../lib/api/queries', () => ({ useSignIn: () => ({ mutateAsync: vi.fn() }) }))
afterEach(() => vi.unstubAllGlobals())

it('renders conditional fields and submits only the shown values', async () => {
  const fetchMock = vi
    .fn()
    .mockResolvedValueOnce({
      ok: true,
      json: async () => ({
        name: 'Intake',
        fields: [
          { fieldId: 'urgent', label: 'Urgent', type: 'checkbox', required: false },
          {
            fieldId: 'notes',
            label: 'Notes',
            type: 'text',
            required: true,
            conditions: [{ fieldId: 'urgent', operator: 'is', value: 'true' }],
          },
        ],
      }),
    })
    .mockResolvedValueOnce({ ok: true })
  vi.stubGlobal('fetch', fetchMock)
  render(
    <I18nProvider>
      <PublicFormPage token="capability" />
    </I18nProvider>,
  )
  expect(await screen.findByText('Intake')).toBeTruthy()
  expect(screen.queryByLabelText('Notes')).toBeNull()
  fireEvent.click(screen.getByLabelText('Urgent'))
  fireEvent.change(screen.getByLabelText(/Notes/), { target: { value: 'Details' } })
  fireEvent.click(screen.getByRole('button', { name: 'Submit' }))
  await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2))
  const submission = fetchMock.mock.calls[1]
  if (!submission) throw new Error('Submission was not sent')
  expect(JSON.parse(submission[1].body)).toEqual({
    values: { urgent: true, notes: 'Details' },
  })
  expect(await screen.findByText(/Thank you/)).toBeTruthy()
})
