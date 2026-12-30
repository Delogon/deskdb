import {
  displayCellText,
  formatClipboardCell,
  formatNumericCell,
  type GridColumn,
  type GridRow,
  type GridUser,
  getSelectOptions,
  inputNumberText,
  ownNumberPaste,
  parseClipboardCell,
} from '@deskdb/grid'
import { ChevronLeft, ChevronRight } from 'lucide-react'
import { lazy, type ReactNode, Suspense, useEffect, useId, useRef, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import { dateTimeLocal } from '../lib/calendar'
import { useI18n } from '../lib/i18n'
import { Modal } from './Modal'
import { SimilarRecords } from './SimilarRecords'

const RichTextEditor = lazy(() =>
  import('./RichTextEditor').then((module) => ({ default: module.RichTextEditor })),
)

const control =
  'w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)] disabled:opacity-70'
const button =
  'inline-flex items-center gap-1 rounded-md border border-[var(--db-border)] px-2.5 py-1.5 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'

interface DrawerFieldProps {
  field: GridColumn
  value: unknown
  evaluationError?: string
  users?: readonly GridUser[]
  onSave: (value: unknown) => Promise<void>
}

interface RecordDrawerProps {
  open: boolean
  record?: GridRow
  fields: readonly GridColumn[]
  hiddenFields: ReadonlySet<string>
  users?: readonly GridUser[]
  error?: string | null
  onClose: () => void
  onPrevious?: () => void
  onNext?: () => void
  onSave: (column: string, value: unknown) => Promise<void>
  /** Optional space for record history, comments, and field-specific editors. */
  activity?: ReactNode
  renderField?: (props: DrawerFieldProps) => ReactNode
  /** The table of the record, to list similar records. */
  tableId?: string
  onOpenRecord?: (recordId: string) => void
}

function initialInput(value: unknown, field: GridColumn): string {
  if (field.type === 'dateTime') return dateTimeLocal(value)
  if (field.type === 'number' || field.type === 'rating') {
    return inputNumberText(formatClipboardCell(value, field))
  }
  return value == null ? '' : String(value)
}

export function DrawerField({ field, value, evaluationError, users, onSave }: DrawerFieldProps) {
  const { t } = useI18n()
  const id = useId()
  const labelId = `${id}-label`
  const initial = initialInput(value, field)
  const [draft, setDraft] = useState(initial)
  const [multi, setMulti] = useState(() =>
    Array.isArray(value) ? value.filter((id): id is string => typeof id === 'string') : [],
  )
  const [dirty, setDirty] = useState(false)
  const [pending, setPending] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [editingRich, setEditingRich] = useState(false)
  const busy = useRef(false)
  const options = field.type === 'collaborator' ? (users ?? []) : getSelectOptions(field.options)
  const isRich = field.type === 'longText' && field.options?.richText === true

  useEffect(() => {
    if (!dirty && !pending) {
      setDraft(initial)
      setMulti(
        Array.isArray(value) ? value.filter((id): id is string => typeof id === 'string') : [],
      )
    }
  }, [dirty, initial, pending, value])

  const save = async (next: unknown) => {
    if (busy.current) return false
    busy.current = true
    setPending(true)
    setError(null)
    try {
      await onSave(next)
      setDirty(false)
      return true
    } catch (err) {
      setError(describeError(err))
      return false
    } finally {
      busy.current = false
      setPending(false)
    }
  }

  const saveText = () => {
    if (!dirty || busy.current) return
    if (draft === initial) {
      setDirty(false)
      setError(null)
      return
    }
    try {
      const text = field.type === 'dateTime' && draft ? new Date(draft).toISOString() : draft
      void save(parseClipboardCell(text, field, users))
    } catch {
      setError(t.gridDrawerInvalidValue)
    }
  }

  const errorId = `${id}-error`
  const invalid = error ? { 'aria-invalid': true as const, 'aria-describedby': errorId } : undefined
  const invalidBorder = error ? ' border-[var(--db-danger)]' : ''

  if (field.readOnly) {
    const numeric = formatNumericCell(value, field) !== null
    return (
      <div className="space-y-1">
        <p className="text-sm font-medium">{field.name}</p>
        <p
          className={`min-h-8 rounded-md bg-[var(--db-surface-subtle)] px-3 py-1.5 text-sm ${numeric ? 'text-right font-mono tabular-nums ' : ''}${evaluationError ? 'text-[var(--db-danger)]' : 'text-[var(--db-text-muted)]'}`}
        >
          {evaluationError ?? (displayCellText(value, field, users) || '—')}
        </p>
      </div>
    )
  }

  return (
    <div className="space-y-1.5">
      {field.type === 'multiSelect' ? (
        <p id={labelId} className="text-sm font-medium">
          {field.name}
        </p>
      ) : (
        <label htmlFor={id} className="block text-sm font-medium">
          {field.name}
        </label>
      )}
      {isRich ? (
        editingRich ? (
          <Suspense fallback={<p className="text-xs text-[var(--db-text-muted)]">{t.loading}</p>}>
            <RichTextEditor
              value={initial}
              ariaLabel={field.name}
              saveLabel={t.save}
              cancelLabel={t.cancel}
              onCommit={(next) =>
                void save(next || null).then((saved) => {
                  if (saved) setEditingRich(false)
                })
              }
              onCancel={() => {
                setEditingRich(false)
                setError(null)
              }}
            />
          </Suspense>
        ) : (
          <button
            type="button"
            id={id}
            className={`${control} min-h-20 whitespace-pre-wrap text-left`}
            onClick={() => setEditingRich(true)}
          >
            {formatClipboardCell(value, field, users) || t.gridDrawerEditRich}
          </button>
        )
      ) : field.type === 'multiSelect' ? (
        <fieldset
          aria-labelledby={labelId}
          disabled={pending}
          className="space-y-2 rounded-lg border border-[var(--db-border)] p-2.5"
        >
          <div className="flex flex-wrap gap-1.5">
            {options.map((option) => (
              <label
                key={option.id}
                className="inline-flex items-center gap-1.5 rounded-md bg-[var(--db-surface-subtle)] px-2 py-1.5 text-xs"
              >
                <input
                  type="checkbox"
                  className="accent-[var(--db-accent)]"
                  checked={multi.includes(option.id)}
                  onChange={(e) => {
                    setMulti(
                      e.target.checked
                        ? [...multi, option.id]
                        : multi.filter((id) => id !== option.id),
                    )
                    setDirty(true)
                  }}
                />
                {option.name}
              </label>
            ))}
          </div>
          {dirty ? (
            <button type="button" className={button} onClick={() => void save(multi)}>
              {t.gridBulkApply}
            </button>
          ) : null}
        </fieldset>
      ) : field.type === 'singleSelect' || field.type === 'collaborator' ? (
        <select
          id={id}
          className={control}
          disabled={pending}
          value={initial}
          onChange={(e) => void save(e.target.value || null)}
        >
          <option value="">{t.gridBulkEmpty}</option>
          {options.map((option) => (
            <option key={option.id} value={option.id}>
              {option.name}
            </option>
          ))}
        </select>
      ) : field.type === 'checkbox' ? (
        <input
          id={id}
          type="checkbox"
          className="h-5 w-5 accent-[var(--db-accent)]"
          disabled={pending}
          checked={Boolean(value)}
          onChange={(e) => void save(e.target.checked)}
        />
      ) : field.type === 'longText' ? (
        <textarea
          id={id}
          className={`${control} min-h-28 resize-y`}
          value={draft}
          disabled={pending}
          onBlur={saveText}
          onChange={(e) => {
            setDraft(e.target.value)
            setDirty(true)
          }}
        />
      ) : (
        <input
          id={id}
          className={`${control}${invalidBorder}${field.type === 'number' ? ' text-right font-mono tabular-nums' : ''}`}
          {...invalid}
          value={draft}
          disabled={pending}
          type={
            field.type === 'date' ? 'date' : field.type === 'dateTime' ? 'datetime-local' : 'text'
          }
          step={field.type === 'dateTime' ? '0.001' : undefined}
          inputMode={['number', 'rating'].includes(field.type) ? 'decimal' : undefined}
          onBlur={saveText}
          onPaste={(e) => {
            const next = field.type === 'number' ? ownNumberPaste(e) : null
            if (next === null) return
            e.preventDefault()
            setDraft(next)
            setDirty(true)
          }}
          onChange={(e) => {
            setDraft(e.target.value)
            setDirty(true)
          }}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
              e.preventDefault()
              saveText()
            } else if (e.key === 'Escape' && dirty) {
              e.preventDefault()
              e.stopPropagation()
              setDraft(initial)
              setDirty(false)
              setError(null)
            }
          }}
        />
      )}
      {error ? (
        <p id={errorId} role="alert" className="text-xs text-[var(--db-danger)]">
          {error}
        </p>
      ) : null}
    </div>
  )
}

export function RecordDrawer({
  open,
  record,
  fields,
  hiddenFields,
  users,
  error,
  onClose,
  onPrevious,
  onNext,
  onSave,
  activity,
  renderField,
  tableId,
  onOpenRecord,
}: RecordDrawerProps) {
  const { t } = useI18n()
  const primary = fields.find((field) => field.isPrimary)
  const title =
    record && primary ? formatClipboardCell(record.values[primary.id], primary, users) : ''
  const hidden = fields.filter((field) => hiddenFields.has(field.id))
  const render = (field: GridColumn) => {
    if (!record) return null
    const props = {
      field,
      users,
      value: record.values[field.id],
      evaluationError: record.evaluationErrors?.[field.id]?.message,
      onSave: (value: unknown) => onSave(field.id, value),
    }
    return (
      <div key={`${record.id}:${field.id}`}>
        {renderField?.(props) ?? <DrawerField {...props} />}
      </div>
    )
  }

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={title.trim() || t.gridDrawerRecord}
      closeLabel={t.close}
      placement="right"
    >
      <div className="space-y-4">
        <div className="flex items-center justify-between gap-2">
          <button type="button" className={button} onClick={onPrevious} disabled={!onPrevious}>
            <ChevronLeft size={14} aria-hidden="true" />
            {t.gridDrawerPrevious}
          </button>
          <button type="button" className={button} onClick={onNext} disabled={!onNext}>
            {t.gridDrawerNext}
            <ChevronRight size={14} aria-hidden="true" />
          </button>
        </div>
        {error ? (
          <p role="alert" className="text-sm text-[var(--db-danger)]">
            {error}
          </p>
        ) : null}
        {record ? (
          <>
            <div className="space-y-4">
              {fields.filter((field) => !hiddenFields.has(field.id)).map(render)}
            </div>
            {hidden.length ? (
              <details className="space-y-4 rounded-lg border border-[var(--db-border)] p-3">
                <summary className="cursor-pointer text-sm font-medium focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]">
                  {t.gridDrawerHidden}
                </summary>
                <div className="space-y-4">{hidden.map(render)}</div>
              </details>
            ) : null}
            {activity}
            {tableId && onOpenRecord ? (
              <SimilarRecords tableId={tableId} recordId={record.id} onOpen={onOpenRecord} />
            ) : null}
          </>
        ) : open && !error ? (
          <p role="status" className="text-sm text-[var(--db-text-muted)]">
            {t.loading}
          </p>
        ) : null}
      </div>
    </Modal>
  )
}
