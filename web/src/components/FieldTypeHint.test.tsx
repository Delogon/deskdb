import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { tableOptions } from '../lib/api/queries'
import { healthKeys } from '../lib/api/tableHealth'
import { I18nProvider } from '../lib/i18n'
import { FieldConversion } from './FieldConversion'
import { FieldHeaderMenu } from './FieldHeaderMenu'
import FieldTypeHint from './FieldTypeHint'

const anchor = { top: 10, left: 10, bottom: 30, right: 100, width: 90, height: 20 }

function client() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } })
  queryClient.setQueryData(tableOptions('t1').queryKey, { id: 't1', baseId: 'b1' } as never)
  queryClient.setQueryData([...healthKeys.base('b1'), 't1'], {
    findings: [
      {
        kind: 'field.type_candidate',
        severity: 'advice',
        dismissed: false,
        fields: [{ id: 'f1', name: 'State' }],
        evidence: { type: 'singleSelect', options: {}, values: 6 },
      },
    ],
  })
  return queryClient
}

describe('field type suggestion', () => {
  it('is an entry of the field menu, reached with the arrow keys', async () => {
    const onReview = vi.fn()
    render(
      <QueryClientProvider client={client()}>
        <I18nProvider>
          <FieldHeaderMenu
            field={{ id: 'f1', name: 'State', type: 'text' }}
            anchorRect={anchor}
            onClose={() => undefined}
            onEdit={() => undefined}
            hint={<FieldTypeHint tableId="t1" fieldId="f1" onReview={onReview} />}
          />
        </I18nProvider>
      </QueryClientProvider>,
    )
    const hint = screen.getByRole('menuitem', { name: 'Suggested: Single select, 6 values' })
    const all = screen.getByRole('menuitem', { name: 'All suggestions' })
    expect(all.getAttribute('href')).toBe('/bases/b1?tab=suggestions')
    fireEvent.keyDown(screen.getByRole('menu'), { key: 'End' })
    expect(document.activeElement).toBe(all)
    fireEvent.keyDown(screen.getByRole('menu'), { key: 'ArrowUp' })
    expect(document.activeElement).toBe(hint)
    fireEvent.click(hint)
    expect(onReview).toHaveBeenCalledWith({ type: 'singleSelect', options: {} })
  })

  it('opens the conversion with its preview', async () => {
    const preview = vi.fn(async () => ({
      convertedRows: 30,
      emptyRows: 0,
      lossyRows: 2,
      samples: [],
      defaultCleared: false,
      token: 'x'.repeat(64),
      impact: { direct: [], transitive: [], total: 0 },
      background: false,
    }))
    const spec = { type: 'date', options: { readAs: { dateOrder: 'dmy' } } }
    render(
      <I18nProvider>
        <FieldConversion
          targets={['number', 'date']}
          typeLabel={(type) => type}
          actions={{ preview, confirm: async () => undefined }}
          onBack={() => undefined}
          initial={spec}
        />
      </I18nProvider>,
    )
    expect(await screen.findByText(/clear the values in 2 records/)).toBeTruthy()
    expect(preview).toHaveBeenCalledWith(spec)
  })
})
