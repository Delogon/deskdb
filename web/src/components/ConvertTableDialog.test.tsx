import { fireEvent, render, screen } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  type Conversion,
  type ConversionPreflight,
  useConversionActions,
  useConversionPreflight,
  useTableConversion,
} from '../lib/api/tableConversion'
import { I18nProvider } from '../lib/i18n'
import { ConvertTableDialog } from './ConvertTableDialog'

vi.mock('../lib/api/tableConversion', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../lib/api/tableConversion')>()),
  useTableConversion: vi.fn(),
  useConversionPreflight: vi.fn(),
  useConversionActions: vi.fn(),
}))

const start = { mutateAsync: vi.fn(async () => ({})), isPending: false, error: null }
const cancel = { mutate: vi.fn(), isPending: false, error: null }

function preflight(extra: Partial<ConversionPreflight> = {}): ConversionPreflight {
  return {
    direction: 'to_time_series',
    tableId: 't1',
    tableName: 'Readings',
    canStart: true,
    blockers: [],
    notes: [{ kind: 'new_ids', text: 'server text' }],
    timeFields: [{ id: 'f1', name: 'At' }],
    seriesFields: [{ id: 'f2', name: 'Device' }],
    timeFieldId: 'f1',
    records: 200_000,
    trashed: 3,
    from: '2025-01-01T00:00:00Z',
    to: '2026-01-01T00:00:00Z',
    width: 'month',
    proposedWidth: 'month',
    partitions: 15,
    maxPartitions: 500,
    needBytes: 50 * 1024 ** 2,
    freeBytes: 10 * 1024 ** 3,
    historyEntries: 0,
    comments: 0,
    estimatedSeconds: 30,
    ...extra,
  }
}

function conversion(extra: Partial<Conversion> = {}): Conversion {
  return {
    id: 'c1',
    tableId: 't1',
    direction: 'to_time_series',
    phase: 'copy',
    copied: 50_000,
    total: 200_000,
    percent: 23,
    cancelRequested: false,
    createdAt: '2026-12-01T00:00:00Z',
    result: {},
    ...extra,
  }
}

function mock(p: ConversionPreflight, latest: Conversion | null = null) {
  vi.mocked(useConversionPreflight).mockReturnValue({
    data: p,
    isPending: false,
    isFetching: false,
    error: null,
  } as unknown as ReturnType<typeof useConversionPreflight>)
  vi.mocked(useTableConversion).mockReturnValue({ data: latest } as ReturnType<
    typeof useTableConversion
  >)
  vi.mocked(useConversionActions).mockReturnValue({ start, cancel } as unknown as ReturnType<
    typeof useConversionActions
  >)
}

function renderDialog() {
  render(
    <I18nProvider>
      <ConvertTableDialog tableId="t1" name="Readings" onClose={() => {}} />
    </I18nProvider>,
  )
}

describe('ConvertTableDialog', () => {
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
    vi.clearAllMocks()
  })

  it('starts only after the table name is typed', () => {
    mock(preflight())
    renderDialog()
    expect(screen.getByText(/200,000 records, 3 of them in the trash/)).toBeTruthy()
    expect(screen.getByText(/Every record gets a new id made from its time/)).toBeTruthy()
    const go = screen.getByRole('button', { name: 'Convert' }) as HTMLButtonElement
    expect(go.disabled).toBe(true)
    fireEvent.change(screen.getByLabelText(/Type the table’s name to confirm/), {
      target: { value: 'Readings' },
    })
    expect(go.disabled).toBe(false)
    fireEvent.click(screen.getByLabelText('Device'))
    fireEvent.click(go)
    // The time field and width shown, also when left as proposed.
    expect(start.mutateAsync).toHaveBeenCalledWith({
      seriesFieldIds: ['f2'],
      timeFieldId: 'f1',
      width: 'month',
      typedName: 'Readings',
    })
  })

  it('lists what blocks the conversion and cannot start', () => {
    mock(
      preflight({
        canStart: false,
        blockers: [
          { kind: 'link_field', text: 'server text', names: ['Device', 'Site'] },
          { kind: 'empty_times', text: 'server text', count: 12, names: ['At'] },
        ],
      }),
    )
    renderDialog()
    expect(
      screen.getByText(/Delete them \(and empty them from the trash\) first: Device, Site/),
    ).toBeTruthy()
    expect(screen.getByText(/12 records have no time in “At”/)).toBeTruthy()
    expect(screen.queryByLabelText(/Type the table’s name/)).toBeNull()
    expect((screen.getByRole('button', { name: 'Convert' }) as HTMLButtonElement).disabled).toBe(
      true,
    )
  })

  it('follows a running conversion and cancels it', () => {
    mock(preflight(), conversion())
    renderDialog()
    expect(screen.getByText('Copying records: 50,000 of 200,000')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Cancel conversion' }))
    expect(cancel.mutate).toHaveBeenCalled()
  })

  it('offers no cancel once the tables are swapped', () => {
    mock(preflight(), conversion({ phase: 'swapped', percent: 99 }))
    renderDialog()
    expect(screen.queryByRole('button', { name: 'Cancel conversion' })).toBeNull()
  })
})
