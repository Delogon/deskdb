import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import '../lib/api/client'
import { client } from '../lib/api/generated/client.gen'
import { I18nProvider } from '../lib/i18n'
import { PublicFormPage } from './PublicFormPage'

// Node's Request wants an absolute address; the app is served from its own origin.
client.setConfig({ baseUrl: 'http://localhost' })
vi.mock('../lib/api/queries', () => ({ useSignIn: () => ({ mutateAsync: vi.fn() }) }))
afterEach(() => vi.unstubAllGlobals())

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })

const contract = {
  name: 'Intake',
  viewId: 'view',
  configured: true,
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
}

function renderForm() {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nProvider>
        <PublicFormPage token="capability" />
      </I18nProvider>
    </QueryClientProvider>,
  )
}

it('renders conditional fields and submits only the shown values', async () => {
  const fetchMock = vi
    .fn()
    .mockResolvedValueOnce(json(contract))
    .mockResolvedValueOnce(new Response(null, { status: 204 }))
  vi.stubGlobal('fetch', fetchMock)
  renderForm()
  expect(await screen.findByText('Intake')).toBeTruthy()
  expect(screen.queryByLabelText('Notes')).toBeNull()
  fireEvent.click(screen.getByLabelText('Urgent'))
  fireEvent.change(screen.getByLabelText(/Notes/), { target: { value: 'Details' } })
  fireEvent.click(screen.getByRole('button', { name: 'Submit' }))
  await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2))
  const submission = fetchMock.mock.calls[1]?.[0] as Request
  expect(new URL(submission.url).pathname).toBe('/api/v1/forms/capability/responses')
  expect(submission.headers.get('Accept-Language')).toBeTruthy()
  expect(JSON.parse(await submission.text())).toEqual({
    values: { urgent: true, notes: 'Details' },
  })
  expect(await screen.findByText(/Thank you/)).toBeTruthy()
})

it('asks a visitor to sign in when the form needs it', async () => {
  vi.stubGlobal(
    'fetch',
    vi.fn().mockResolvedValue(json({ status: 401, title: 'Unauthorized', detail: 'Sign in' }, 401)),
  )
  renderForm()
  expect(await screen.findByRole('button', { name: 'Sign in' })).toBeTruthy()
})

it('says so when the form is closed', async () => {
  vi.stubGlobal(
    'fetch',
    vi.fn().mockResolvedValue(json({ status: 404, title: 'Not found', detail: 'No form' }, 404)),
  )
  renderForm()
  expect(await screen.findByText(/no longer|closed/i)).toBeTruthy()
})
