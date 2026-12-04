import { act, fireEvent, render, screen } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { useTable } from '../lib/api/queries'
import {
  useCreateWebhook,
  useManageWebhook,
  useRedeliverWebhook,
  useWebhookDeliveries,
  useWebhookDelivery,
  useWebhooks,
  WEBHOOK_EVENTS,
  type Webhook,
} from '../lib/api/webhooks'
import { I18nProvider } from '../lib/i18n'
import { WebhooksModal } from './WebhooksModal'

vi.mock('../lib/api/queries', () => ({ useTable: vi.fn() }))
vi.mock('../lib/api/webhooks', async (original) => ({
  WEBHOOK_EVENTS: (await original<typeof import('../lib/api/webhooks')>()).WEBHOOK_EVENTS,
  useWebhooks: vi.fn(),
  useCreateWebhook: vi.fn(),
  useManageWebhook: vi.fn(),
  useWebhookDeliveries: vi.fn(),
  useWebhookDelivery: vi.fn(),
  useRedeliverWebhook: vi.fn(),
}))

const hook: Webhook = {
  id: 'wh-1',
  baseId: 'b-1',
  name: 'CRM sync',
  url: 'https://example.org/hook',
  events: ['record.created'],
  enabled: false,
  payloadTemplate: '',
  secretHint: 'Ab3x',
  disabledReason: '5 deliveries in a row failed.',
  consecutiveFailures: 5,
  createdAt: '2026-12-01T10:00:00Z',
  updatedAt: '2026-12-01T10:00:00Z',
}

const create = vi.fn()
const update = vi.fn()
const rotate = vi.fn()
const remove = vi.fn()
const redeliver = vi.fn()

function mutation(fn: ReturnType<typeof vi.fn>) {
  return { mutate: fn, isPending: false, error: null, reset: vi.fn() }
}

function renderModal() {
  render(
    <I18nProvider>
      <WebhooksModal open onClose={() => {}} baseId="b-1" tables={[{ id: 't-1', name: 'Leads' }]} />
    </I18nProvider>,
  )
}

describe('WebhooksModal', () => {
  beforeAll(() => {
    if (typeof HTMLDialogElement !== 'undefined' && !HTMLDialogElement.prototype.showModal) {
      HTMLDialogElement.prototype.showModal = function showModal() {
        this.setAttribute('open', '')
      }
      HTMLDialogElement.prototype.close = function close() {
        this.removeAttribute('open')
      }
    }
  })

  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    for (const fn of [create, update, rotate, remove, redeliver]) fn.mockReset()
    vi.mocked(useWebhooks).mockReturnValue({ data: [hook] } as unknown as ReturnType<
      typeof useWebhooks
    >)
    vi.mocked(useCreateWebhook).mockReturnValue(
      mutation(create) as unknown as ReturnType<typeof useCreateWebhook>,
    )
    vi.mocked(useManageWebhook).mockReturnValue({
      update: mutation(update),
      rotate: mutation(rotate),
      remove: mutation(remove),
    } as unknown as ReturnType<typeof useManageWebhook>)
    vi.mocked(useRedeliverWebhook).mockReturnValue(
      mutation(redeliver) as unknown as ReturnType<typeof useRedeliverWebhook>,
    )
    vi.mocked(useTable).mockReturnValue({ data: undefined } as unknown as ReturnType<
      typeof useTable
    >)
    vi.mocked(useWebhookDeliveries).mockReturnValue({
      data: {
        items: [
          {
            id: 'd-1',
            event: 'record.created',
            status: 'failed',
            attempts: 10,
            createdAt: '2026-12-01T10:00:00Z',
            lastStatusCode: 500,
          },
        ],
        next: '',
      },
    } as unknown as ReturnType<typeof useWebhookDeliveries>)
    vi.mocked(useWebhookDelivery).mockReturnValue({
      data: {
        id: 'd-1',
        event: 'record.created',
        status: 'failed',
        attempts: 1,
        createdAt: '2026-12-01T10:00:00Z',
        body: '{"event":"record.created"}',
        attemptLog: [
          {
            attempt: 1,
            manual: false,
            startedAt: '2026-12-01T10:00:00Z',
            durationMs: 42,
            statusCode: 500,
            success: false,
            error: '',
            response: 'upstream broke',
          },
        ],
      },
    } as unknown as ReturnType<typeof useWebhookDelivery>)
  })

  it('lists webhooks with why one was turned off, and turns it on again', () => {
    renderModal()
    expect(screen.getByText('CRM sync')).toBeTruthy()
    expect(screen.getByText('Turned off: 5 deliveries in a row failed.')).toBeTruthy()
    fireEvent.click(screen.getByRole('checkbox', { name: 'On' }))
    expect(update).toHaveBeenCalledWith({ webhookId: 'wh-1', body: { enabled: true } })
  })

  it('creates a webhook and shows its secret once', () => {
    renderModal()
    fireEvent.click(screen.getByRole('button', { name: 'New webhook' }))
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Chat' } })
    fireEvent.change(screen.getByLabelText('URL'), { target: { value: 'https://chat.example/in' } })
    fireEvent.change(screen.getByLabelText('Table'), { target: { value: 't-1' } })
    fireEvent.click(screen.getByRole('checkbox', { name: 'Fields changed' }))
    fireEvent.click(screen.getByRole('button', { name: 'Create webhook' }))
    expect(create).toHaveBeenCalledWith(
      {
        name: 'Chat',
        url: 'https://chat.example/in',
        events: WEBHOOK_EVENTS.filter((e) => e.startsWith('record.') || e === 'field.changed'),
        enabled: true,
        payloadTemplate: '',
        tableId: 't-1',
      },
      expect.anything(),
    )
    const onSuccess = create.mock.calls[0]?.[1]?.onSuccess as (c: unknown) => void
    act(() => onSuccess({ secret: 'whsec_abc', webhook: hook }))
    const field = screen.getByLabelText('Signing secret') as HTMLInputElement
    expect(field.value).toBe('whsec_abc')
  })

  it('shows the delivery log with attempts and redelivers', () => {
    renderModal()
    fireEvent.click(screen.getByRole('button', { name: 'Deliveries of CRM sync' }))
    fireEvent.click(screen.getByRole('button', { name: /Record created/ }))
    expect(screen.getByText('upstream broke')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Send again' }))
    expect(redeliver).toHaveBeenCalledWith('d-1', expect.anything())
  })
})
