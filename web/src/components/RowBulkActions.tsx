import {
  encodeClipboardHTML,
  encodeTSV,
  formatClipboardCell,
  type GridCellEdit,
  type GridColumn,
  type GridRow,
  type GridUser,
  getSelectOptions,
  isOwnCopy,
  ownNumberPaste,
  parseClipboardCell,
  parseTSV,
  pasteReadings,
  readGridClipboard,
  rememberCopy,
} from '@deskdb/grid'
import { ClipboardPaste, Copy, Files, Pencil, Trash2, X } from 'lucide-react'
import { type FormEvent, useId, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import { fill, useI18n } from '../lib/i18n'
import { Modal } from './Modal'
import { useToast } from './Toast'
import { inputDialog } from './ui/classes'

interface RowBulkActionsProps {
  rows: readonly GridRow[]
  columns: readonly GridColumn[]
  writableColumns: readonly GridColumn[]
  users?: readonly GridUser[]
  onDelete: () => Promise<void>
  onDuplicate: () => Promise<void>
  onApply: (edits: GridCellEdit[]) => Promise<void>
  onClear: () => void
  /**
   * Every record that matches the view's filter is selected: edits and
   * deletes then run as a job over the filter instead of over the loaded rows.
   * total says how many match, as a person reads it.
   */
  byFilter?: {
    total: string
    onSet: (columnId: string, value: unknown) => Promise<void>
    onDelete: () => Promise<void>
  }
}

const control = inputDialog
const toolbarButton =
  'inline-flex min-h-8 shrink-0 items-center gap-1.5 rounded-md px-2.5 py-1 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)] disabled:opacity-50'

export function RowBulkActions({
  rows,
  columns,
  writableColumns,
  users,
  onDelete,
  onDuplicate,
  onApply,
  onClear,
  byFilter,
}: RowBulkActionsProps) {
  const { t } = useI18n()
  const { notify } = useToast()
  const fieldLabel = useId()
  const valueLabel = useId()
  const [dialog, setDialog] = useState<'set' | 'paste' | 'delete' | null>(null)
  const [fieldId, setFieldId] = useState('')
  const [text, setText] = useState('')
  const [multiIds, setMultiIds] = useState<string[]>([])
  const [pending, setPending] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const field = writableColumns.find((column) => column.id === fieldId)

  const show = (next: 'set' | 'paste' | 'delete') => {
    setError(null)
    setFieldId('')
    setText('')
    setMultiIds([])
    setDialog(next)
  }

  const run = async (operation: () => Promise<void>) => {
    if (pending) return
    setError(null)
    setPending(true)
    try {
      await operation()
      setDialog(null)
    } catch (err) {
      if (dialog) setError(describeError(err))
      else notify(describeError(err), 'error')
    } finally {
      setPending(false)
    }
  }

  const copy = async () => {
    const data = rows.map((row) =>
      columns.map((col) => formatClipboardCell(row.values[col.id], col, users)),
    )
    const tsv = encodeTSV(data)
    if (!navigator.clipboard) throw new Error(t.gridBulkCopyFailed)
    if (typeof ClipboardItem === 'function' && navigator.clipboard.write) {
      try {
        await navigator.clipboard.write([
          new ClipboardItem({
            'text/plain': new Blob([tsv], { type: 'text/plain' }),
            'text/html': new Blob([encodeClipboardHTML(data)], { type: 'text/html' }),
          }),
        ])
        notify(t.gridBulkCopied)
        return
      } catch {
        // Some browsers support only text writes for the current origin.
      }
    }
    await navigator.clipboard.writeText(tsv)
    notify(t.gridBulkCopied)
  }

  const setField = async () => {
    if (!field) return
    let value: unknown
    try {
      value =
        field.type === 'multiSelect'
          ? multiIds
          : parseClipboardCell(
              field.type === 'dateTime' && text ? new Date(text).toISOString() : text,
              field,
              users,
            )
    } catch {
      throw new Error(fill(t.gridPasteInvalid, { field: field.name }))
    }
    if (byFilter) {
      await byFilter.onSet(field.id, value)
      return
    }
    await onApply(rows.map(({ id }) => ({ rowId: id, columnId: field.id, value })))
  }

  const paste = async () => {
    const matrix = parseTSV(text)
    if (
      (matrix.length !== 1 && matrix.length !== rows.length) ||
      matrix.some((line) => line.length > columns.length)
    ) {
      throw new Error(t.gridBulkPasteShape)
    }
    const readings = pasteReadings(matrix, columns, isOwnCopy(text))
    const edits: GridCellEdit[] = []
    rows.forEach(({ id }, index) => {
      const line = matrix[matrix.length === 1 ? 0 : index]
      line?.forEach((value, i) => {
        const column = columns[i]
        if (!column || column.readOnly) return
        try {
          edits.push({
            rowId: id,
            columnId: column.id,
            value: parseClipboardCell(value, column, users, readings[i]),
          })
        } catch {
          throw new Error(fill(t.gridPasteInvalid, { field: column.name }))
        }
      })
    })
    await onApply(edits)
  }

  const submit = (event: FormEvent) => {
    event.preventDefault()
    if (dialog === 'delete' && byFilter) {
      void run(byFilter.onDelete)
      return
    }
    void run(dialog === 'paste' ? paste : setField)
  }

  if (!rows.length) return null
  const options = field?.type === 'collaborator' ? (users ?? []) : getSelectOptions(field?.options)

  return (
    <>
      <section
        aria-label={t.gridBulkActions}
        className="absolute right-2 bottom-10 left-2 z-[60] mx-auto flex w-fit max-w-[calc(100%-1rem)] flex-wrap items-center justify-center gap-1 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-elevated)] px-2 py-1.5 shadow-lg"
      >
        <span className="px-2 text-xs font-semibold">
          {byFilter
            ? fill(t.largeBulkAll, { total: byFilter.total })
            : fill(t.gridBulkSelected, { count: rows.length })}
        </span>
        {byFilter ? null : (
          <>
            <button
              type="button"
              className={toolbarButton}
              disabled={pending}
              onClick={() => void run(onDuplicate)}
            >
              <Files aria-hidden="true" size={14} />
              {t.gridBulkDuplicate}
            </button>
            <button
              type="button"
              className={toolbarButton}
              disabled={pending}
              onClick={() => void run(copy)}
            >
              <Copy aria-hidden="true" size={14} />
              {t.gridBulkCopy}
            </button>
          </>
        )}
        <button
          type="button"
          className={toolbarButton}
          disabled={pending || !writableColumns.length}
          onClick={() => show('set')}
        >
          <Pencil aria-hidden="true" size={14} />
          {t.gridBulkSet}
        </button>
        {byFilter ? null : (
          <button
            type="button"
            className={toolbarButton}
            disabled={pending || !columns.some((column) => !column.readOnly)}
            onClick={() => show('paste')}
          >
            <ClipboardPaste aria-hidden="true" size={14} />
            {t.gridBulkPaste}
          </button>
        )}
        <button
          type="button"
          className={`${toolbarButton} text-[var(--db-danger)]`}
          disabled={pending}
          onClick={() => (byFilter ? show('delete') : void run(onDelete))}
        >
          <Trash2 aria-hidden="true" size={14} />
          {t.deleteSelected}
        </button>
        <button
          type="button"
          aria-label={t.gridBulkClear}
          className={toolbarButton}
          disabled={pending}
          onClick={onClear}
        >
          <X aria-hidden="true" size={14} />
        </button>
      </section>
      <Modal
        open={dialog !== null}
        onClose={() => setDialog(null)}
        title={
          dialog === 'paste'
            ? t.gridBulkPaste
            : dialog === 'delete'
              ? t.largeBulkDeleteTitle
              : t.gridBulkSet
        }
        closeLabel={t.close}
      >
        <form className="space-y-4" onSubmit={submit}>
          {error ? (
            <p role="alert" className="text-sm text-[var(--db-danger)]">
              {error}
            </p>
          ) : null}
          {dialog === 'delete' && byFilter ? (
            <p className="text-sm">{fill(t.largeBulkDeleteBody, { total: byFilter.total })}</p>
          ) : dialog === 'paste' ? (
            <div className="space-y-2">
              <label htmlFor={valueLabel} className="block text-sm font-medium">
                {t.gridBulkClipboard}
              </label>
              <textarea
                id={valueLabel}
                value={text}
                onChange={(event) => setText(event.target.value)}
                onPaste={(event) => {
                  const parsed = readGridClipboard(event.clipboardData)
                  if (!parsed) return
                  event.preventDefault()
                  const next = encodeTSV(parsed)
                  const own = isOwnCopy(
                    event.clipboardData.getData('text/plain'),
                    event.clipboardData.getData('text/html'),
                  )
                  if (own) rememberCopy(next)
                  setText(next)
                }}
                className={control}
                rows={5}
                required
                disabled={pending}
              />
              <p className="text-xs text-[var(--db-text-muted)]">{t.gridBulkPasteShape}</p>
            </div>
          ) : (
            <>
              <div className="space-y-1">
                <label htmlFor={fieldLabel} className="block text-sm font-medium">
                  {t.fieldName}
                </label>
                <select
                  id={fieldLabel}
                  className={control}
                  required
                  value={fieldId}
                  disabled={pending}
                  onChange={(event) => {
                    setFieldId(event.target.value)
                    setText('')
                    setMultiIds([])
                  }}
                >
                  <option value="">{t.gridBulkChooseField}</option>
                  {writableColumns.map((column) => (
                    <option key={column.id} value={column.id}>
                      {column.name}
                    </option>
                  ))}
                </select>
              </div>
              {byFilter ? (
                <p className="text-xs text-[var(--db-text-muted)]">
                  {fill(t.largeBulkSetNote, { total: byFilter.total })}
                </p>
              ) : null}
              {field ? (
                <div className="space-y-1">
                  <label htmlFor={valueLabel} className="block text-sm font-medium">
                    {t.gridBulkValue}
                  </label>
                  {field.type === 'multiSelect' ? (
                    <select
                      id={valueLabel}
                      className={control}
                      multiple
                      value={multiIds}
                      disabled={pending}
                      onChange={(event) =>
                        setMultiIds(Array.from(event.target.selectedOptions, ({ value }) => value))
                      }
                    >
                      {options.map((option) => (
                        <option key={option.id} value={option.id}>
                          {option.name}
                        </option>
                      ))}
                    </select>
                  ) : field.type === 'checkbox' ||
                    field.type === 'singleSelect' ||
                    field.type === 'collaborator' ? (
                    <select
                      id={valueLabel}
                      className={control}
                      value={text}
                      disabled={pending}
                      onChange={(event) => setText(event.target.value)}
                    >
                      <option value="">{t.gridBulkEmpty}</option>
                      {field.type === 'checkbox' ? (
                        <>
                          <option value="true">{t.gridBulkYes}</option>
                          <option value="false">{t.gridBulkNo}</option>
                        </>
                      ) : (
                        options.map((option) => (
                          <option key={option.id} value={option.id}>
                            {option.name}
                          </option>
                        ))
                      )}
                    </select>
                  ) : field.type === 'longText' ? (
                    <textarea
                      id={valueLabel}
                      className={control}
                      rows={3}
                      value={text}
                      disabled={pending}
                      onChange={(event) => setText(event.target.value)}
                    />
                  ) : (
                    <input
                      id={valueLabel}
                      className={control}
                      type={
                        field.type === 'date'
                          ? 'date'
                          : field.type === 'dateTime'
                            ? 'datetime-local'
                            : 'text'
                      }
                      inputMode={
                        field.type === 'number' || field.type === 'rating' ? 'decimal' : undefined
                      }
                      value={text}
                      disabled={pending}
                      onChange={(event) => setText(event.target.value)}
                      onPaste={(event) => {
                        const next = field.type === 'number' ? ownNumberPaste(event) : null
                        if (next === null) return
                        event.preventDefault()
                        setText(next)
                      }}
                    />
                  )}
                </div>
              ) : null}
            </>
          )}
          <div className="flex justify-end gap-2">
            <button
              type="button"
              disabled={pending}
              onClick={() => setDialog(null)}
              className="rounded-lg border border-[var(--db-border)] px-3 py-2 text-sm font-medium"
            >
              {t.cancel}
            </button>
            <button
              type="submit"
              disabled={pending || (dialog !== 'paste' && dialog !== 'delete' && !field)}
              className="rounded-lg bg-[var(--db-accent)] px-3 py-2 text-sm font-medium text-[var(--db-accent-text)] disabled:opacity-60"
            >
              {pending
                ? t.saving
                : dialog === 'delete'
                  ? t.largeBulkDeleteConfirm
                  : t.gridBulkApply}
            </button>
          </div>
        </form>
      </Modal>
    </>
  )
}
