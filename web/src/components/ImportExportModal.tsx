import { Download, Upload } from 'lucide-react'
import { type FormEvent, useEffect, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import type { Field, Filter, ImportPreview, ImportResult, Sort } from '../lib/api/generated'
import { fill, type Messages, useI18n } from '../lib/i18n'
import {
  commitImport,
  downloadExport,
  type ImportColumnMap,
  requestImportPreview,
} from '../lib/transfer'
import { ImportShapeSuggestions, type ShapeChoice } from './ImportShapeSuggestions'
import { Modal } from './Modal'

const CREATABLE = [
  'text',
  'longText',
  'number',
  'checkbox',
  'singleSelect',
  'multiSelect',
  'date',
  'dateTime',
  'email',
  'url',
  'phone',
  'rating',
] as const

const ctrl =
  'w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1.5 text-xs text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
const btn =
  'inline-flex min-h-8 items-center gap-1.5 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] px-3 py-1.5 text-xs font-medium text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
const primary =
  'inline-flex min-h-8 items-center gap-1.5 rounded-lg bg-[var(--db-accent)] px-3 py-1.5 text-xs font-medium text-[var(--db-accent-text)] hover:bg-[var(--db-accent-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'

function SelectRow({
  label,
  value,
  onChange,
  options,
}: {
  label: string
  value: string
  onChange: (value: string) => void
  options: readonly [string, string][]
}) {
  return (
    <label className="block text-xs font-medium">
      {label}
      <select className={`${ctrl} mt-1`} value={value} onChange={(e) => onChange(e.target.value)}>
        {options.map(([val, text]) => (
          <option key={val} value={val}>
            {text}
          </option>
        ))}
      </select>
    </label>
  )
}

/** The sentence that proposes the personal data flag for a column. */
function personalSuggestionText(t: Messages, kind: string, by?: string): string {
  const text = personalKindText(t, kind)
  return by === 'name' && !text.includes('(') ? `${text} ${t.importPersonalByName}` : text
}

function personalKindText(t: Messages, kind: string): string {
  switch (kind) {
    case 'email':
      return t.importPersonalEmail
    case 'phone':
      return t.importPersonalPhone
    case 'address':
      return t.importPersonalAddress
    case 'national_id':
      return t.importPersonalNationalId
    case 'birthdate':
      return t.importPersonalBirthdate
    case 'name':
      return t.importPersonalName
    case 'sensitive':
      return t.importPersonalSensitive
    default:
      return t.importPersonalIban
  }
}

interface ColDraft {
  index: number
  header: string
  action: 'map' | 'create' | 'skip'
  fieldId: string
  fieldName: string
  fieldType: string
  fieldOptions?: Record<string, unknown>
  samples: string[]
  /** What the column looks like when it looks like personal data. */
  suggestedPersonal?: string
  suggestedPersonalBy?: string
  personal: boolean
}

export interface ImportExportModalProps {
  open: boolean
  mode: 'import' | 'export'
  tableId: string
  fields: readonly Field[]
  viewId?: string
  visibleFieldIds: readonly string[]
  filter?: Filter
  sorts?: readonly Sort[]
  search?: string
  onClose: () => void
  onImported: (summary: string) => void
  onExported: () => void
}

export function ImportExportModal({
  open,
  mode,
  tableId,
  fields,
  viewId,
  visibleFieldIds,
  filter,
  sorts,
  search,
  onClose,
  onImported,
  onExported,
}: ImportExportModalProps) {
  const { locale: uiLocale, t } = useI18n()
  // A link names records, which no spreadsheet cell can carry.
  const writable = fields.filter((f) => !f.readOnly && !f.virtual && f.type !== 'attachment')
  const matchable = writable.filter((f) => f.type !== 'multiSelect')
  const defaultMatch = matchable[0]?.id ?? ''

  const [exportFormat, setExportFormat] = useState<'csv' | 'xlsx' | 'json'>('csv')
  const [exportLocale, setExportLocale] = useState<'en' | 'de'>(uiLocale)

  const [sourceKind, setSourceKind] = useState<'file' | 'paste'>('file')
  const [file, setFile] = useState<File | undefined>()
  const [pasteText, setPasteText] = useState('')
  const [hasHeader, setHasHeader] = useState(true)
  const [delimiter, setDelimiter] = useState('')
  const [importLocale, setImportLocale] = useState('')
  const [dateOrder, setDateOrder] = useState('')
  const [sheet, setSheet] = useState('')
  const [importMode, setImportMode] = useState<'append' | 'replace' | 'upsert'>('append')
  const [matchFieldId, setMatchFieldId] = useState('')
  const [skipInvalid, setSkipInvalid] = useState(false)
  const [preview, setPreview] = useState<ImportPreview | undefined>()
  const [columns, setColumns] = useState<ColDraft[]>([])
  const [result, setResult] = useState<ImportResult | undefined>()
  const [shape, setShape] = useState<ShapeChoice>({})
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | undefined>()

  useEffect(() => {
    if (!open) return
    setExportLocale(uiLocale)
    setError(undefined)
    setResult(undefined)
    setPreview(undefined)
    setColumns([])
    setFile(undefined)
    setPasteText('')
    setHasHeader(true)
    setDelimiter('')
    setImportLocale('')
    setDateOrder('')
    setSheet('')
    setImportMode('append')
    setSkipInvalid(false)
    setShape({})
    setMatchFieldId(defaultMatch)
  }, [open, uiLocale, defaultMatch])

  const loadPreview = async (
    ov?: Partial<{
      file: File
      text: string
      hasHeader: boolean
      delimiter: string
      locale: string
      dateOrder: string
      sheet: string
    }>,
  ) => {
    const f = ov && 'file' in ov ? ov.file : file
    const txt = ov && 'text' in ov ? (ov.text ?? '') : pasteText
    if ((sourceKind === 'file' && !f) || (sourceKind === 'paste' && !txt.trim())) {
      setError(t.importChooseSource)
      return
    }
    setBusy(true)
    setError(undefined)
    setResult(undefined)
    try {
      const next = await requestImportPreview(tableId, {
        file: sourceKind === 'file' ? f : undefined,
        text: sourceKind === 'paste' ? txt : undefined,
        hasHeader: ov?.hasHeader ?? hasHeader,
        delimiter: (ov?.delimiter ?? delimiter) || undefined,
        locale: (ov?.locale ?? importLocale) || undefined,
        dateOrder: (ov?.dateOrder ?? dateOrder) || undefined,
        sheet: (ov?.sheet ?? sheet) || undefined,
      })
      setPreview(next)
      setShape({})
      setColumns(
        (next.columns ?? []).map((c) => ({
          index: c.index,
          header: c.header,
          action: (c.suggestedAction === 'map' || c.suggestedAction === 'skip'
            ? c.suggestedAction
            : 'create') as 'map' | 'create' | 'skip',
          fieldId: c.suggestedFieldId ?? '',
          fieldName: c.header,
          fieldType: c.inferredType || 'text',
          fieldOptions: c.inferredOptions,
          samples: c.sampleValues ?? [],
          suggestedPersonal: c.suggestedPersonal,
          suggestedPersonalBy: c.suggestedPersonalBy,
          personal: false,
        })),
      )
      if (next.activeSheet) setSheet(next.activeSheet)
      if (!matchFieldId && defaultMatch) setMatchFieldId(defaultMatch)
    } catch (err) {
      setError(describeError(err))
    } finally {
      setBusy(false)
    }
  }

  const handleExport = async (e: FormEvent) => {
    e.preventDefault()
    if (busy) return
    setBusy(true)
    setError(undefined)
    try {
      await downloadExport(tableId, {
        format: exportFormat,
        viewId,
        fieldIds: visibleFieldIds.length ? [...visibleFieldIds] : undefined,
        filter,
        sorts: sorts?.length ? [...sorts] : undefined,
        search: search || undefined,
        locale: exportFormat === 'json' ? undefined : exportLocale,
      })
      onExported()
      onClose()
    } catch (err) {
      setError(describeError(err))
    } finally {
      setBusy(false)
    }
  }

  const handleCommit = async (e: FormEvent) => {
    e.preventDefault()
    if (busy || !preview) return
    setBusy(true)
    setError(undefined)
    setResult(undefined)
    try {
      const ts = preview.suggestions?.timeSeries
      const hier = preview.suggestions?.hierarchy
      const mapped: ImportColumnMap[] = columns.map((c) =>
        // A parent column is read by the hierarchy; a new time series has no field to map to
        shape.hierarchy && hier && c.index === hier.parentColumn
          ? { index: c.index, action: 'skip' }
          : c.action === 'map' && !(shape.timeSeries && ts)
            ? { index: c.index, action: 'map', fieldId: c.fieldId || undefined }
            : c.action === 'create'
              ? {
                  index: c.index,
                  action: 'create',
                  fieldName: c.fieldName.trim() || c.header,
                  fieldType: c.fieldType,
                  fieldOptions:
                    c.fieldType === preview.columns?.[c.index]?.inferredType
                      ? c.fieldOptions
                      : undefined,
                  personalData: c.personal || undefined,
                }
              : { index: c.index, action: 'skip' },
      )
      const res = await commitImport(
        tableId,
        {
          file: sourceKind === 'file' ? file : undefined,
          text: sourceKind === 'paste' ? pasteText : undefined,
        },
        {
          mode: importMode,
          matchFieldId: importMode === 'upsert' ? matchFieldId || undefined : undefined,
          hasHeader,
          delimiter: delimiter || preview.delimiter || undefined,
          locale: importLocale || preview.locale || undefined,
          dateOrder: dateOrder || preview.dateOrder || undefined,
          sheet: sheet || preview.activeSheet || undefined,
          skipInvalid,
          columns: mapped,
          timeSeries:
            shape.timeSeries && ts
              ? {
                  tableName: shape.timeSeries.tableName.trim(),
                  timeColumn: ts.timeColumn,
                  seriesColumns: ts.seriesColumns,
                }
              : undefined,
          hierarchy:
            shape.hierarchy && hier
              ? {
                  parentColumn: hier.parentColumn,
                  keyColumn: hier.keyColumn,
                  fieldName: shape.hierarchy.fieldName.trim() || undefined,
                }
              : undefined,
        },
      )
      setResult(res)
      if (res.applied) {
        onImported(
          res.createdTable
            ? fill(t.shapeTimeSeriesDone, {
                name: res.createdTable.name,
                created: res.created,
              })
            : fill(t.importDoneSummary, {
                created: res.created,
                updated: res.updated,
                skipped: res.skipped,
              }),
        )
        if (!res.errors?.length && !res.missingParentCount) onClose()
      }
    } catch (err) {
      setError(describeError(err))
    } finally {
      setBusy(false)
    }
  }

  const updateCol = (index: number, patch: Partial<ColDraft>) =>
    setColumns((cur) => cur.map((c) => (c.index === index ? { ...c, ...patch } : c)))

  const localeOptions: [string, string][] = [
    ['en', t.transferLocaleEn],
    ['de', t.transferLocaleDe],
  ]

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={mode === 'export' ? t.exportTitle : t.importTitle}
      closeLabel={t.close}
      maxWidthClass={mode === 'import' && preview ? 'max-w-4xl' : 'max-w-lg'}
    >
      {error ? (
        <p
          role="alert"
          className="mb-3 rounded-lg bg-[var(--db-danger-soft)] px-3 py-2 text-xs text-[var(--db-danger)]"
        >
          {error}
        </p>
      ) : null}

      {mode === 'export' ? (
        <form onSubmit={handleExport} className="space-y-4">
          <p className="text-xs text-[var(--db-text-muted)]">{t.exportScopeHint}</p>
          <div className="space-y-2">
            <SelectRow
              label={t.exportFormat}
              value={exportFormat}
              onChange={(v) => setExportFormat(v as 'csv' | 'xlsx' | 'json')}
              options={[
                ['csv', 'CSV (.csv)'],
                ['xlsx', 'Excel (.xlsx)'],
                ['json', 'JSON (.json)'],
              ]}
            />
            {exportFormat !== 'json' ? (
              <SelectRow
                label={t.transferLocale}
                value={exportLocale}
                onChange={(v) => setExportLocale(v as 'en' | 'de')}
                options={localeOptions}
              />
            ) : null}
          </div>
          <div className="flex justify-end gap-2">
            <button type="button" className={btn} onClick={onClose}>
              {t.cancel}
            </button>
            <button type="submit" className={primary} disabled={busy}>
              <Download size={14} aria-hidden="true" />
              {busy ? t.loading : t.exportAction}
            </button>
          </div>
        </form>
      ) : !preview ? (
        <div className="space-y-4">
          <div className="flex gap-2" role="tablist" aria-label={t.importTitle}>
            {(['file', 'paste'] as const).map((kind) => (
              <button
                key={kind}
                type="button"
                role="tab"
                aria-selected={sourceKind === kind}
                className={sourceKind === kind ? primary : btn}
                onClick={() => setSourceKind(kind)}
              >
                {kind === 'file' ? t.importUploadTab : t.importPasteTab}
              </button>
            ))}
          </div>

          {sourceKind === 'file' ? (
            <label className="block space-y-1 text-xs font-medium">
              <span>{t.importFileLabel}</span>
              <input
                type="file"
                accept=".csv,.tsv,.txt,.xlsx"
                className={ctrl}
                onChange={(e) => {
                  const chosen = e.currentTarget.files?.[0]
                  setFile(chosen)
                  if (chosen) void loadPreview({ file: chosen })
                }}
              />
            </label>
          ) : (
            <label className="block space-y-1 text-xs font-medium">
              <span>{t.importPasteLabel}</span>
              <textarea
                rows={7}
                className={`${ctrl} font-mono`}
                placeholder={t.importPastePlaceholder}
                value={pasteText}
                onChange={(e) => setPasteText(e.target.value)}
              />
            </label>
          )}

          <div className="grid grid-cols-2 gap-2">
            <SelectRow
              label={t.transferLocale}
              value={importLocale}
              onChange={setImportLocale}
              options={[['', t.importAuto], ...localeOptions]}
            />
            <SelectRow
              label={t.importDelimiter}
              value={delimiter}
              onChange={setDelimiter}
              options={[
                ['', t.importAuto],
                [',', ','],
                [';', ';'],
                ['tab', 'Tab'],
              ]}
            />
          </div>

          <label className="flex w-fit items-center gap-2 text-xs">
            <input
              type="checkbox"
              checked={hasHeader}
              onChange={(e) => setHasHeader(e.target.checked)}
            />
            {t.importHasHeader}
          </label>

          <div className="flex justify-end gap-2">
            <button type="button" className={btn} onClick={onClose}>
              {t.cancel}
            </button>
            <button
              type="button"
              className={primary}
              disabled={busy || (sourceKind === 'file' ? !file : !pasteText.trim())}
              onClick={() => void loadPreview()}
            >
              <Upload size={14} aria-hidden="true" />
              {busy ? t.loading : t.importPreviewAction}
            </button>
          </div>
        </div>
      ) : (
        <form onSubmit={handleCommit} className="space-y-4">
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-[var(--db-surface-subtle)] px-3 py-2 text-xs">
            <span>
              {fill(t.importDetectedInfo, {
                rows: preview.totalRows,
                locale: preview.locale.toUpperCase(),
                decimal: preview.decimalSeparator,
                dateOrder: preview.dateOrder.toUpperCase(),
              })}
            </span>
            <button type="button" className={btn} onClick={() => setPreview(undefined)}>
              {t.importChangeSource}
            </button>
          </div>

          <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
            <SelectRow
              label={t.importMode}
              value={importMode}
              onChange={(v) => setImportMode(v as 'append' | 'replace' | 'upsert')}
              options={[
                ['append', t.importModeAppend],
                ['replace', t.importModeReplace],
                ['upsert', t.importModeUpsert],
              ]}
            />
            {importMode === 'upsert' ? (
              <SelectRow
                label={t.importMatchField}
                value={matchFieldId}
                onChange={setMatchFieldId}
                options={matchable.map((f) => [f.id, f.name])}
              />
            ) : null}
            {preview.sheets && preview.sheets.length > 1 ? (
              <SelectRow
                label={t.importSheet}
                value={sheet}
                onChange={(v) => {
                  setSheet(v)
                  void loadPreview({ sheet: v })
                }}
                options={preview.sheets.map((s) => [s, s])}
              />
            ) : null}
            <SelectRow
              label={t.transferLocale}
              value={importLocale || preview.locale}
              onChange={(v) => {
                setImportLocale(v)
                void loadPreview({ locale: v })
              }}
              options={localeOptions}
            />
            <SelectRow
              label={t.importDateOrder}
              value={dateOrder || preview.dateOrder}
              onChange={(v) => {
                setDateOrder(v)
                void loadPreview({ dateOrder: v })
              }}
              options={[
                ['ymd', 'YYYY-MM-DD'],
                ['dmy', 'DD.MM.YYYY / DD/MM/YYYY'],
                ['mdy', 'MM/DD/YYYY'],
              ]}
            />
          </div>

          {importMode === 'replace' ? (
            <p className="rounded-lg bg-[var(--db-surface-subtle)] px-3 py-2 text-xs">
              {t.importReplaceWarning}
            </p>
          ) : null}

          <ImportShapeSuggestions
            suggestions={preview.suggestions}
            headers={columns.map((c) => c.header)}
            tableId={tableId}
            choice={shape}
            onChange={setShape}
            mode={importMode}
            defaultTableName={(file?.name ?? '').replace(/\.[^.]+$/, '') || t.shapeTimeSeriesName}
          />

          <div className="max-h-64 overflow-auto rounded-lg border border-[var(--db-border)]">
            <table className="w-full border-collapse text-left text-xs">
              <thead className="sticky top-0 bg-[var(--db-surface-subtle)] text-[var(--db-text-muted)]">
                <tr>
                  <th className="px-2.5 py-2 font-medium">{t.importSourceCol}</th>
                  <th className="px-2.5 py-2 font-medium">{t.importActionCol}</th>
                  <th className="px-2.5 py-2 font-medium">{t.importTarget}</th>
                  <th className="px-2.5 py-2 font-medium">{t.importSamples}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--db-border-subtle)]">
                {columns.map((col) => (
                  <tr key={col.index}>
                    <td className="px-2.5 py-2 font-medium">{col.header}</td>
                    <td className="px-2.5 py-2">
                      <select
                        aria-label={`${col.header} ${t.importActionCol}`}
                        className={ctrl}
                        value={col.action}
                        onChange={(e) => {
                          const action = e.target.value as 'map' | 'create' | 'skip'
                          updateCol(col.index, {
                            action,
                            fieldId:
                              action === 'map' && !col.fieldId
                                ? (writable[0]?.id ?? '')
                                : col.fieldId,
                          })
                        }}
                      >
                        <option value="map">{t.importMapExisting}</option>
                        <option value="create">{t.importCreateNew}</option>
                        <option value="skip">{t.importSkip}</option>
                      </select>
                    </td>
                    <td className="px-2.5 py-2">
                      {col.action === 'map' ? (
                        <select
                          aria-label={`${col.header} ${t.importTarget}`}
                          className={ctrl}
                          value={col.fieldId}
                          onChange={(e) => updateCol(col.index, { fieldId: e.target.value })}
                        >
                          <option value="">—</option>
                          {writable.map((f) => (
                            <option key={f.id} value={f.id}>
                              {f.name}
                            </option>
                          ))}
                        </select>
                      ) : col.action === 'create' ? (
                        <div className="space-y-1">
                          <div className="flex gap-1.5">
                            <input
                              aria-label={`${col.header} ${t.fieldName}`}
                              className={ctrl}
                              value={col.fieldName}
                              onChange={(e) =>
                                updateCol(col.index, {
                                  fieldName: e.target.value,
                                })
                              }
                            />
                            <select
                              aria-label={`${col.header} ${t.fieldType}`}
                              className={ctrl}
                              value={col.fieldType}
                              onChange={(e) =>
                                updateCol(col.index, {
                                  fieldType: e.target.value,
                                })
                              }
                            >
                              {CREATABLE.map((ft) => (
                                <option key={ft} value={ft}>
                                  {ft}
                                </option>
                              ))}
                            </select>
                          </div>
                          {col.suggestedPersonal ? (
                            <label className="flex items-center gap-1.5 text-xs">
                              <input
                                type="checkbox"
                                checked={col.personal}
                                onChange={(e) =>
                                  updateCol(col.index, {
                                    personal: e.target.checked,
                                  })
                                }
                              />
                              {personalSuggestionText(
                                t,
                                col.suggestedPersonal,
                                col.suggestedPersonalBy,
                              )}
                            </label>
                          ) : null}
                        </div>
                      ) : (
                        <span className="text-[var(--db-text-muted)]">{t.importSkip}</span>
                      )}
                    </td>
                    <td className="max-w-44 truncate px-2.5 py-2 text-[var(--db-text-muted)]">
                      {col.samples.slice(0, 3).join(' · ') || '—'}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>

          {result?.errors?.length ? (
            <div
              role="alert"
              className="max-h-36 space-y-1 overflow-auto rounded-lg border border-[var(--db-danger)] bg-[var(--db-danger-soft)] p-3 text-xs text-[var(--db-danger)]"
            >
              <p className="font-medium">
                {result.applied ? t.importPartialErrors : t.importValidationFailed}
              </p>
              <ul className="list-disc space-y-0.5 pl-4">
                {result.errors.map((err) => (
                  <li key={`${err.row}-${err.column ?? ''}-${err.message}`}>
                    {fill(t.importRowErrorItem, {
                      row: err.row,
                      column: err.column || '—',
                      message: err.message,
                    })}
                  </li>
                ))}
              </ul>
            </div>
          ) : null}

          {result?.applied && result.missingParentCount ? (
            <div
              role="status"
              className="max-h-36 space-y-1 overflow-auto rounded-lg bg-[var(--db-surface-subtle)] p-3 text-xs"
            >
              <p className="font-medium">
                {fill(t.shapeMissingParentsTitle, {
                  count: result.missingParentCount,
                })}
              </p>
              <ul className="list-disc space-y-0.5 pl-4">
                {(result.missingParents ?? []).map((err) => (
                  <li key={`${err.row}-${err.message}`}>
                    {fill(t.importRowErrorItem, {
                      row: err.row,
                      column: err.column || '—',
                      message: err.message,
                    })}
                  </li>
                ))}
              </ul>
            </div>
          ) : null}

          <div className="flex flex-wrap items-center justify-between gap-2">
            <label className="flex items-center gap-2 text-xs">
              <input
                type="checkbox"
                checked={skipInvalid}
                onChange={(e) => setSkipInvalid(e.target.checked)}
              />
              {t.importSkipInvalid}
            </label>
            <div className="flex gap-2">
              <button type="button" className={btn} onClick={onClose}>
                {t.cancel}
              </button>
              <button type="submit" className={primary} disabled={busy}>
                <Upload size={14} aria-hidden="true" />
                {busy ? t.saving : t.importCommitAction}
              </button>
            </div>
          </div>
        </form>
      )}
    </Modal>
  )
}
