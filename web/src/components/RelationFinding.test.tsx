import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeAll, describe, expect, it, vi } from 'vitest'
import { confirmFieldConversion, previewFieldConversion } from '../lib/api/generated'
import type { FindingView } from '../lib/api/tableHealth'
import { I18nProvider } from '../lib/i18n'
import RelationFinding from './RelationFinding'

vi.mock('../lib/api/generated', () => ({
  confirmFieldConversion: vi.fn(async () => ({ data: {}, response: { ok: true } })),
  previewFieldConversion: vi.fn(async () => ({
    response: { ok: true },
    data: {
      convertedRows: 9,
      emptyRows: 0,
      lossyRows: 1,
      samples: [],
      token: 't'.repeat(64),
      link: {
        targetTableName: 'Customers',
        matchedValues: 9,
        unmatchedValues: 1,
        unmatched: ['Zeta'],
        newRecords: 1,
        personal: false,
      },
    },
  })),
}))

const finding = {
  kind: 'links.reference_candidate',
  severity: 'advice',
  dismissed: false,
  fields: [{ id: 'f1', name: 'Customer' }],
  evidence: {
    targetTableId: 't2',
    targetTableName: 'Customers',
    keyFieldId: 'k1',
    keyFieldName: 'Name',
    distinct: 10,
    matched: 9,
    unmatched: 1,
    percent: 90,
  },
} as unknown as FindingView

describe('RelationFinding', () => {
  beforeAll(() => {
    // jsdom has no modal dialogs.
    HTMLDialogElement.prototype.showModal ??= function showModal(this: HTMLDialogElement) {
      this.setAttribute('open', '')
    }
    HTMLDialogElement.prototype.close ??= function close(this: HTMLDialogElement) {
      this.removeAttribute('open')
    }
  })

  it('previews the conversion and confirms it with the choice for unmatched values', async () => {
    render(
      <QueryClientProvider client={new QueryClient()}>
        <I18nProvider>
          <ul>
            <RelationFinding finding={finding} canAct pending={false} />
          </ul>
        </I18nProvider>
      </QueryClientProvider>,
    )
    fireEvent.click(screen.getByRole('button', { name: 'Review' }))
    expect(await screen.findByText('Zeta')).toBeTruthy()
    fireEvent.click(screen.getByLabelText(/Create the missing records/))
    fireEvent.click(screen.getByRole('button', { name: 'Make it a link' }))
    await waitFor(() => expect(confirmFieldConversion).toHaveBeenCalled())
    expect(vi.mocked(previewFieldConversion).mock.calls[0]?.[0].body.type).toBe('link')
    expect(vi.mocked(confirmFieldConversion).mock.calls[0]?.[0].body.options).toMatchObject({
      targetTableId: 't2',
      unmatched: 'create',
    })
  })

  it('offers no action to someone without the schema right', () => {
    render(
      <I18nProvider>
        <ul>
          <RelationFinding finding={finding} canAct={false} pending={false} />
        </ul>
      </I18nProvider>,
    )
    expect(screen.queryByRole('button')).toBeNull()
  })
})
