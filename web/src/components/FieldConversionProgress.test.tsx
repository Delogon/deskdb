import { Grid, type GridColumn } from '@deskdb/grid'
import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../lib/i18n'
import { FieldConversion } from './FieldConversion'
import { FieldHeaderMenu } from './FieldHeaderMenu'

const anchor = { top: 10, left: 10, bottom: 30, right: 100, width: 90, height: 20 }

describe('background field conversion', () => {
  it('shows the progress in the grid header', () => {
    const columns: GridColumn[] = [
      {
        id: 'code',
        name: 'Code',
        type: 'text',
        converting: { label: 'Converting, 42%', percent: 42 },
      },
    ]
    render(<Grid columns={columns} rows={[]} initialRect={{ width: 900, height: 300 }} />)
    expect(screen.getByRole('status', { name: /Converting, 42%/ })).toBeTruthy()
    expect(screen.getByText('42%')).toBeTruthy()
  })

  it('offers to cancel the conversion in the field menu instead of edits', () => {
    const onCancel = vi.fn()
    const onEdit = vi.fn()
    const onTrash = vi.fn()
    const field = { id: 'f1', name: 'Code', type: 'text', converting: { label: 'Converting, 42%' } }
    render(
      <I18nProvider>
        <FieldHeaderMenu
          field={field}
          anchorRect={anchor}
          onClose={() => undefined}
          onEdit={onEdit}
          onTrash={onTrash}
          onCancelConversion={onCancel}
        />
      </I18nProvider>,
    )
    expect(screen.queryByRole('menuitem', { name: /Edit field/ })).toBeNull()
    expect(screen.queryByRole('menuitem', { name: /Move to trash/ })).toBeNull()
    fireEvent.click(screen.getByRole('menuitem', { name: /Cancel conversion \(Converting, 42%\)/ }))
    expect(onCancel).toHaveBeenCalledWith(field)
  })

  it('tells the person when a preview runs in the background', async () => {
    const preview = {
      convertedRows: 12000,
      emptyRows: 0,
      lossyRows: 0,
      samples: [],
      defaultCleared: false,
      token: 'x'.repeat(64),
      impact: { direct: [], transitive: [], total: 0 },
      background: true,
    }
    render(
      <I18nProvider>
        <FieldConversion
          targets={['number']}
          typeLabel={(type) => type}
          actions={{ preview: async () => preview, confirm: async () => undefined }}
          onBack={() => undefined}
        />
      </I18nProvider>,
    )
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'number' } })
    fireEvent.click(screen.getByRole('button', { name: 'Preview conversion' }))
    expect(await screen.findByText(/runs in the background/)).toBeTruthy()
  })
})
