import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeAll, describe, expect, it, vi } from 'vitest'
import type { Field, ImportPreview } from '../lib/api/generated'
import { I18nProvider } from '../lib/i18n'
import * as transfer from '../lib/transfer'
import { ImportExportModal } from './ImportExportModal'

const FIELDS: Field[] = [
  {
    id: 'f-name',
    tableId: 't-1',
    name: 'Name',
    description: '',
    type: 'text',
    options: {},
    ordinal: 0,
    isPrimary: true,
    required: false,
    unique: false,
    readOnly: false,
    virtual: false,
    sortable: true,
  },
  {
    id: 'f-amount',
    tableId: 't-1',
    name: 'Amount',
    description: '',
    type: 'number',
    options: {},
    ordinal: 1,
    isPrimary: false,
    required: false,
    unique: false,
    readOnly: false,
    virtual: false,
    sortable: true,
  },
]

describe('ImportExportModal', () => {
  beforeAll(() => {
    if (typeof HTMLDialogElement !== 'undefined') {
      if (!HTMLDialogElement.prototype.showModal) {
        HTMLDialogElement.prototype.showModal = function showModal() {
          this.setAttribute('open', '')
        }
      }
      if (!HTMLDialogElement.prototype.close) {
        HTMLDialogElement.prototype.close = function close() {
          this.removeAttribute('open')
        }
      }
    }
  })

  it('previews pasted rows, shows row errors, and commits valid import', async () => {
    const previewSpy = vi.spyOn(transfer, 'requestImportPreview').mockResolvedValue({
      format: 'paste',
      delimiter: ';',
      locale: 'de',
      decimalSeparator: ',',
      dateOrder: 'dmy',
      hasHeader: true,
      totalRows: 2,
      columns: [
        {
          index: 0,
          header: 'Name',
          inferredType: 'text',
          suggestedAction: 'map',
          suggestedFieldId: 'f-name',
          sampleValues: ['Alpha'],
        },
        {
          index: 1,
          header: 'Amount',
          inferredType: 'number',
          suggestedAction: 'map',
          suggestedFieldId: 'f-amount',
          sampleValues: ['1.234,56'],
        },
      ],
      sampleRows: [['Alpha', '1.234,56']],
      suggestions: {},
    })
    const commitSpy = vi
      .spyOn(transfer, 'commitImport')
      .mockResolvedValueOnce({
        applied: false,
        created: 0,
        updated: 0,
        deleted: 0,
        skipped: 2,
        errors: [{ row: 3, column: 'Amount', message: 'Invalid number "oops".' }],
      })
      .mockResolvedValueOnce({
        applied: true,
        created: 1,
        updated: 0,
        deleted: 0,
        skipped: 1,
      })

    const onImported = vi.fn()
    const onClose = vi.fn()
    render(
      <I18nProvider>
        <ImportExportModal
          open
          mode="import"
          tableId="t-1"
          fields={FIELDS}
          visibleFieldIds={['f-name', 'f-amount']}
          onClose={onClose}
          onImported={onImported}
          onExported={vi.fn()}
        />
      </I18nProvider>,
    )

    fireEvent.click(screen.getByRole('tab', { name: 'Paste rows' }))
    fireEvent.change(screen.getByRole('textbox'), {
      target: { value: 'Name;Amount\nAlpha;1.234,56\nBeta;oops' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Preview mapping' }))

    await waitFor(() => expect(previewSpy).toHaveBeenCalledTimes(1))
    expect(screen.getByText(/2 rows · DE/)).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Import records' }))
    await waitFor(() => expect(screen.getByText(/Row 3 \(Amount\)/)).toBeTruthy())
    expect(onImported).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('checkbox', { name: 'Skip invalid rows' }))
    fireEvent.click(screen.getByRole('button', { name: 'Import records' }))
    await waitFor(() => expect(commitSpy).toHaveBeenCalledTimes(2))
    expect(onImported).toHaveBeenCalledWith('1 created, 0 updated, 1 skipped')
    expect(onClose).toHaveBeenCalledTimes(1)

    previewSpy.mockRestore()
    commitSpy.mockRestore()
  })

  it('exports the current view with chosen format and locale', async () => {
    const exportSpy = vi.spyOn(transfer, 'downloadExport').mockResolvedValue()
    const onExported = vi.fn()
    const onClose = vi.fn()

    render(
      <I18nProvider>
        <ImportExportModal
          open
          mode="export"
          tableId="t-1"
          viewId="v-1"
          fields={FIELDS}
          visibleFieldIds={['f-name', 'f-amount']}
          search="Alpha"
          onClose={onClose}
          onImported={vi.fn()}
          onExported={onExported}
        />
      </I18nProvider>,
    )

    fireEvent.change(screen.getByLabelText('Locale'), {
      target: { value: 'de' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Export' }))

    await waitFor(() => expect(exportSpy).toHaveBeenCalledTimes(1))
    expect(exportSpy).toHaveBeenCalledWith('t-1', {
      format: 'csv',
      viewId: 'v-1',
      fieldIds: ['f-name', 'f-amount'],
      filter: undefined,
      sorts: undefined,
      search: 'Alpha',
      locale: 'de',
    })
    expect(onExported).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenCalledTimes(1)

    exportSpy.mockRestore()
  })

  it('proposes the personal data flag for a column that looks like it, and sends it when ticked', async () => {
    const previewSpy = vi.spyOn(transfer, 'requestImportPreview').mockResolvedValue({
      format: 'paste',
      delimiter: ';',
      locale: 'en',
      decimalSeparator: '.',
      dateOrder: 'ymd',
      hasHeader: true,
      totalRows: 1,
      columns: [
        {
          index: 0,
          header: 'Contact',
          inferredType: 'email',
          suggestedAction: 'create',
          suggestedPersonal: 'email',
          sampleValues: ['ada@example.org'],
        },
      ],
      sampleRows: [['ada@example.org']],
      suggestions: {},
    })
    const commitSpy = vi.spyOn(transfer, 'commitImport').mockResolvedValue({
      applied: true,
      created: 1,
      updated: 0,
      deleted: 0,
      skipped: 0,
    })
    render(
      <I18nProvider>
        <ImportExportModal
          open
          mode="import"
          tableId="t-1"
          fields={FIELDS}
          visibleFieldIds={['f-name']}
          onClose={vi.fn()}
          onImported={vi.fn()}
          onExported={vi.fn()}
        />
      </I18nProvider>,
    )
    fireEvent.click(screen.getByRole('tab', { name: 'Paste rows' }))
    fireEvent.change(screen.getByRole('textbox'), {
      target: { value: 'Contact\nada@example.org' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Preview mapping' }))
    await waitFor(() => expect(previewSpy).toHaveBeenCalled())

    const box = (await screen.findByLabelText(
      'Looks like e-mail addresses: mark as personal data',
    )) as HTMLInputElement
    expect(box.checked).toBe(false)
    fireEvent.click(box)
    fireEvent.click(screen.getByRole('button', { name: 'Import records' }))
    await waitFor(() => expect(commitSpy).toHaveBeenCalledTimes(1))
    const plan = commitSpy.mock.calls[0]?.[2]
    expect(plan?.columns?.[0]).toMatchObject({
      action: 'create',
      personalData: true,
    })

    previewSpy.mockRestore()
    commitSpy.mockRestore()
  })

  // M7-D17
  const shapePreview: ImportPreview = {
    format: 'paste',
    delimiter: ',',
    locale: 'en',
    decimalSeparator: '.',
    dateOrder: 'ymd',
    hasHeader: true,
    totalRows: 48112,
    columns: [
      {
        index: 0,
        header: 'At',
        inferredType: 'dateTime',
        suggestedAction: 'create',
        sampleValues: [],
      },
      {
        index: 1,
        header: 'Device',
        inferredType: 'text',
        suggestedAction: 'create',
        sampleValues: [],
      },
      {
        index: 2,
        header: 'Temp',
        inferredType: 'number',
        suggestedAction: 'create',
        sampleValues: [],
      },
    ],
    sampleRows: [],
    suggestions: {
      timeSeries: {
        timeColumn: 0,
        seriesColumns: [1],
        measureColumns: [2],
        rows: 48112,
        series: 48,
        intervalSeconds: 300,
        fromMs: 0,
        toMs: 1,
        reasons: [
          { code: 'rows', values: { rows: 48112 } },
          {
            code: 'interval',
            values: { seconds: 300, series: 48, regularPercent: 97 },
          },
        ],
      },
    },
  }

  const renderImport = () =>
    render(
      <I18nProvider>
        <ImportExportModal
          open
          mode="import"
          tableId="t-1"
          fields={FIELDS}
          visibleFieldIds={['f-name']}
          onClose={vi.fn()}
          onImported={vi.fn()}
          onExported={vi.fn()}
        />
      </I18nProvider>,
    )

  it('proposes a time series with its reasons and limits, and sends the plan only when accepted', async () => {
    const previewSpy = vi.spyOn(transfer, 'requestImportPreview').mockResolvedValue(shapePreview)
    const commitSpy = vi.spyOn(transfer, 'commitImport').mockResolvedValue({
      applied: true,
      created: 48112,
      updated: 0,
      deleted: 0,
      skipped: 0,
      createdTable: { id: 'n1', name: 'Readings', timeSeries: true },
    })
    renderImport()
    fireEvent.click(screen.getByRole('tab', { name: 'Paste rows' }))
    fireEvent.change(screen.getByRole('textbox'), {
      target: { value: 'At,Device,Temp\n1,2,3' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Preview mapping' }))
    await screen.findByText('This looks like a time series')
    expect(screen.getByText(/48,112 rows/)).toBeTruthy()
    expect(screen.getByText(/one reading about every 5 minutes/)).toBeTruthy()
    expect(screen.getByText('The time of a reading cannot be changed afterwards.')).toBeTruthy()

    // Declined: nothing about a time series is sent.
    fireEvent.click(screen.getByRole('button', { name: 'Import records' }))
    await waitFor(() => expect(commitSpy).toHaveBeenCalledTimes(1))
    expect(commitSpy.mock.calls[0]?.[2]?.timeSeries).toBeUndefined()

    // Accepted.
    fireEvent.click(screen.getByLabelText('Import as a new time series'))
    fireEvent.change(screen.getByLabelText('Name of the new table'), {
      target: { value: 'Readings' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Import records' }))
    await waitFor(() => expect(commitSpy).toHaveBeenCalledTimes(2))
    expect(commitSpy.mock.calls[1]?.[2]?.timeSeries).toEqual({
      tableName: 'Readings',
      timeColumn: 0,
      seriesColumns: [1],
    })
    previewSpy.mockRestore()
    commitSpy.mockRestore()
  })

  it('refuses to offer a hierarchy that runs in a circle', async () => {
    const previewSpy = vi.spyOn(transfer, 'requestImportPreview').mockResolvedValue({
      ...shapePreview,
      suggestions: {
        hierarchy: {
          parentColumn: 1,
          keyColumn: 0,
          withParent: 3,
          roots: 0,
          missing: 0,
          ambiguous: 0,
          depth: 0,
          loop: true,
          loopRows: [1, 3, 2, 1],
          reasons: [],
        },
      },
    })
    renderImport()
    fireEvent.click(screen.getByRole('tab', { name: 'Paste rows' }))
    fireEvent.change(screen.getByRole('textbox'), {
      target: { value: 'a,b\n1,2' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Preview mapping' }))
    await screen.findByText('This looks like a hierarchy')
    expect(screen.getByRole('alert').textContent).toContain('1, 3, 2, 1')
    expect(screen.queryByRole('checkbox', { name: /as the parent/ })).toBeNull()
    previewSpy.mockRestore()
  })
})
