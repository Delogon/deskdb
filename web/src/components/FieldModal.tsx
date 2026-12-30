import { FieldTypeIcon } from '@deskdb/grid'
import { type FormEvent, useId, useRef, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import type { Impact } from '../lib/api/generated'
import { isComputedType } from '../lib/fieldTypes'
import { useI18n } from '../lib/i18n'
import { DependencyImpact } from './DependencyImpact'
import { EmbeddingSettings } from './EmbeddingSettings'
import {
  FieldConversion,
  type FieldConversionActions,
  type FieldConversionSpec,
} from './FieldConversion'
import {
  DefaultValueInput,
  formatDefault,
  formatMultiDefault,
  hasDefault,
  MultiDefaultInput,
  parseDefault,
} from './field-modal/defaultValue'
import { FieldTypePicker } from './field-modal/FieldTypePicker'
import { type FieldTypeId, fieldTypeLabel } from './field-modal/fieldTypeCatalog'
import { mergedSelect, savedOptions } from './field-modal/selectOptions'
import { type Drafts, editorFor, parseDrafts } from './field-modal/typeOptions'
import {
  type DefaultDraft,
  type DraftContext,
  type EditorEnv,
  headingClassName,
  inputClassName,
  type Options,
  sectionClassName,
} from './field-modal/types'
import { Modal } from './Modal'
import { PersonalDataField } from './PersonalDataField'

export interface FieldModalSubmit {
  name: string
  type: string
  description: string
  options?: Record<string, unknown>
  expectedOptions?: Record<string, unknown>
  required: boolean
  unique: boolean
  defaultValue?: unknown
  clearDefault?: boolean
}

export interface FieldModalProps {
  open: boolean
  mode: 'create' | 'edit'
  initialField?: {
    id: string
    name: string
    type: string
    description?: string
    options?: Record<string, unknown>
    required?: boolean
    unique?: boolean
    defaultValue?: unknown
    readOnly?: boolean
    conversionTargets?: readonly string[] | null
  }
  users?: readonly { id: string; name: string }[]
  fields?: readonly { id: string; name: string }[]
  linkFields?: readonly { id: string; name: string; targetTableId: string }[]
  loadTargetFields?: (tableId: string) => Promise<readonly { id: string; name: string }[]>
  /** The tables of the base, which a link field can point at. */
  tables?: readonly { id: string; name: string }[]
  /** The table the field belongs to, which a link may point at too. */
  tableId?: string
  pending?: boolean
  error?: string | null
  onMerge?: (
    sourceIds: string[],
    targetId: string,
    expectedOptions: Record<string, unknown> | undefined,
  ) => Promise<Record<string, unknown>>
  merging?: boolean
  conversion?: FieldConversionActions
  /** Opens at the preview of this type change (a suggestion). */
  suggested?: FieldConversionSpec
  dependencyPreview?: { data?: Impact; isFetching: boolean; error: Error | null }
  onClose: () => void
  onSubmit: (payload: FieldModalSubmit) => Promise<void> | void
}

const NO_FIELDS: readonly { id: string; name: string }[] = []
const NO_TABLES: readonly { id: string; name: string }[] = []
const NO_LINK_FIELDS: readonly { id: string; name: string; targetTableId: string }[] = []

/** Whether a field of the type can be required to differ from every other. */
const canBeUnique = (type: string) =>
  !isComputedType(type) && type !== 'checkbox' && type !== 'multiSelect' && type !== 'link'

/**
 * The dialog to add a field or change one. It holds the name, description,
 * required and unique flags and the default value; the options of each type
 * of field are drafted by that type's editor (see `field-modal/typeOptions`).
 * The dialog is filled in once, when it is mounted: the caller mounts a new
 * one for each field it opens (a `key`), so a refresh of the table while it
 * is open never puts a stale field back over what the member did.
 */
export function FieldModal({
  open,
  mode,
  initialField,
  users = [],
  fields = NO_FIELDS,
  linkFields = NO_LINK_FIELDS,
  loadTargetFields,
  tables = NO_TABLES,
  tableId,
  pending = false,
  error = null,
  onMerge,
  merging = false,
  conversion,
  suggested,
  dependencyPreview,
  onClose,
  onSubmit,
}: FieldModalProps) {
  const { t } = useI18n()
  const initial = mode === 'edit' ? initialField : undefined
  const draftContext: DraftContext = { mode, initial: initial?.options, fields, tableId }
  const initialType = initial?.type ?? 'text'

  const [conversionOpen, setConversionOpen] = useState(Boolean(suggested))
  const [name, setName] = useState(initial?.name ?? '')
  const [selectedType, setSelectedType] = useState<string>(initialType)
  const [description, setDescription] = useState(initial?.description ?? '')
  const [drafts, setDrafts] = useState<Drafts>(() => parseDrafts(initial?.options, draftContext))
  const [required, setRequired] = useState(Boolean(initial?.required))
  const [unique, setUnique] = useState(Boolean(initial?.unique))
  const [defaultValue, setDefaultValue] = useState<DefaultDraft>(() => ({
    input: formatDefault(initialType, initial?.defaultValue),
    multi: initialType === 'multiSelect' ? formatMultiDefault(initial?.defaultValue) : [],
  }))
  const hadInitialDefault = hasDefault(initial?.defaultValue)
  const [localError, setLocalError] = useState<string | null>(null)

  const nameId = useId()
  const descId = useId()
  const defaultValueId = useId()

  // Editors change the drafts they are given; the latest are kept for callbacks that run later.
  const draftsRef = useRef(drafts)
  draftsRef.current = drafts
  const updateDrafts = (update: (current: Drafts) => Drafts) => {
    const next = update(draftsRef.current)
    draftsRef.current = next
    setDrafts(next)
    setLocalError(null)
    const fitted = editorFor(selectedType, next, setDrafts)
    if (fitted) setDefaultValue(fitted.fitDefault)
  }

  const isReadOnlyType =
    isComputedType(selectedType) || (mode === 'edit' && Boolean(initial?.readOnly))
  const supportsUnique = !isReadOnlyType && canBeUnique(selectedType)
  // A link has no default value: it names records that exist.
  const supportsDefault = !isReadOnlyType && selectedType !== 'link'

  const env = (type: string): EditorEnv => ({
    mode,
    type,
    fieldId: initial?.id,
    tableId,
    error,
    pending,
    merging,
    tables,
    linkFields,
    loadTargetFields,
    onMerge: onMerge
      ? async (sourceIds, targetId) => {
          const saved = await onMerge(sourceIds, targetId, draftsRef.current.select.expected)
          const merged = mergedSelect(
            draftsRef.current.select,
            defaultValue,
            sourceIds,
            targetId,
            saved,
          )
          setDrafts((current) => ({ ...current, select: merged.draft }))
          setDefaultValue(merged.value)
          setLocalError(null)
        }
      : undefined,
  })

  const chooseType = (next: FieldTypeId) => {
    if (next === selectedType) return
    setSelectedType(next)
    const chosen = editorFor(next, drafts, setDrafts)
    if (chosen) setDrafts(chosen.choose(env(next)))
    setLocalError(null)
    setDefaultValue({ input: '', multi: [] })
    if (!canBeUnique(next)) setUnique(false)
    if (isComputedType(next)) setRequired(false)
  }

  const waitingForImpact = Boolean(
    dependencyPreview && (dependencyPreview.isFetching || !dependencyPreview.data),
  )
  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault()
    if (pending || merging || waitingForImpact || dependencyPreview?.error) return
    const trimmedName = name.trim()
    if (!trimmedName) {
      setLocalError(t.fieldModalEmptyFieldName)
      return
    }

    const editor = editorFor(selectedType, drafts, setDrafts)
    const problem = editor?.validate(t)
    if (problem) {
      setLocalError(problem)
      return
    }

    const parsed =
      isReadOnlyType || selectedType === 'link'
        ? ({ ok: true, empty: true } as const)
        : parseDefault(
            selectedType,
            defaultValue.input,
            defaultValue.multi,
            { ratingMax: drafts.rating.max },
            t,
          )
    if (!parsed.ok) {
      setLocalError(parsed.error)
      return
    }

    setLocalError(null)
    const payload: FieldModalSubmit = {
      name: trimmedName,
      type: selectedType,
      description: description.trim(),
      required: isReadOnlyType ? false : required,
      unique: supportsUnique ? unique : false,
    }

    const options: Options | undefined = editor?.build(draftContext)
    if (options !== undefined) {
      payload.options = options
      if (mode === 'edit' && editor?.expected) payload.expectedOptions = editor.expected()
    }

    if (!parsed.empty) {
      payload.defaultValue = parsed.value
    } else if (mode === 'edit' && hadInitialDefault) {
      payload.clearDefault = true
    }

    await onSubmit(payload)
  }

  const conversionTargets = initialField?.conversionTargets ?? []
  const displayError = localError ?? error
  const editor = editorFor(selectedType, drafts, updateDrafts)
  const saved = savedOptions(drafts.select)

  if (conversionOpen && conversion) {
    return (
      <Modal
        open={open}
        onClose={onClose}
        title={t.fieldConversionChange}
        closeLabel={t.close}
        maxWidthClass="max-w-2xl"
      >
        <FieldConversion
          targets={conversionTargets}
          typeLabel={(type) => fieldTypeLabel(type, t)}
          actions={conversion}
          initial={suggested}
          onBack={() => setConversionOpen(false)}
        />
      </Modal>
    )
  }

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={mode === 'edit' ? t.fieldModalEditFieldTitle : t.createFieldTitle}
      closeLabel={t.close}
      maxWidthClass="max-w-2xl"
    >
      <form onSubmit={handleSubmit} className="space-y-4">
        {displayError ? (
          <div
            role="alert"
            className="rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
          >
            {displayError}
          </div>
        ) : null}

        <div className="max-h-[70vh] space-y-4 overflow-y-auto pr-1">
          <div className="grid gap-3 sm:grid-cols-2">
            <div>
              <label htmlFor={nameId} className="mb-1.5 block text-sm font-medium">
                {t.fieldName}
              </label>
              <input
                id={nameId}
                type="text"
                required
                maxLength={120}
                value={name}
                onChange={(e) => setName(e.target.value)}
                className={inputClassName}
              />
            </div>

            <div>
              <label htmlFor={descId} className="mb-1.5 block text-sm font-medium">
                {t.fieldDescription}
              </label>
              <input
                id={descId}
                type="text"
                maxLength={2000}
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                className={inputClassName}
              />
            </div>
          </div>

          {/* The type is chosen when the field is made, and shown as it is afterwards. */}
          {mode === 'create' ? (
            <FieldTypePicker selected={selectedType} onSelect={chooseType} />
          ) : (
            <div className="flex items-center justify-between rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-subtle)] px-3 py-2">
              <span className="text-xs font-medium text-[var(--db-text-muted)]">{t.fieldType}</span>
              <div className="flex items-center gap-2">
                <span className="inline-flex items-center gap-1.5 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1 text-xs font-medium text-[var(--db-text)]">
                  <FieldTypeIcon type={selectedType} />
                  <span>{fieldTypeLabel(selectedType, t)}</span>
                </span>
                {conversion && conversionTargets.length > 0 ? (
                  <button
                    type="button"
                    disabled={pending || merging}
                    className="rounded-md px-2.5 py-1 text-xs font-medium text-[var(--db-accent)] hover:bg-[var(--db-accent-soft)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)] disabled:opacity-60"
                    onClick={() => setConversionOpen(true)}
                  >
                    {t.fieldConversionChange}
                  </button>
                ) : null}
              </div>
            </div>
          )}

          {editor?.render(env(selectedType), t)}

          {!isReadOnlyType ? (
            <section className={sectionClassName}>
              <h2 className={headingClassName}>{t.fieldModalValidationAndDefaults}</h2>

              <div className="flex flex-wrap gap-4">
                <label className="flex cursor-pointer items-center gap-2 text-sm text-[var(--db-text)]">
                  <input
                    type="checkbox"
                    checked={required}
                    onChange={(e) => setRequired(e.target.checked)}
                    className="h-4 w-4 rounded accent-[var(--db-accent)]"
                  />
                  <span>{t.fieldModalRequiredLabel}</span>
                </label>

                {supportsUnique ? (
                  <label className="flex cursor-pointer items-center gap-2 text-sm text-[var(--db-text)]">
                    <input
                      type="checkbox"
                      checked={unique}
                      onChange={(e) => setUnique(e.target.checked)}
                      className="h-4 w-4 rounded accent-[var(--db-accent)]"
                    />
                    <span>{t.fieldModalUniqueLabel}</span>
                  </label>
                ) : null}
              </div>

              {!supportsDefault ? null : selectedType === 'multiSelect' ? (
                <MultiDefaultInput
                  value={defaultValue.multi}
                  onChange={(multi) => setDefaultValue((current) => ({ ...current, multi }))}
                  options={saved}
                  t={t}
                />
              ) : (
                <div>
                  <label htmlFor={defaultValueId} className="mb-1 block text-xs font-medium">
                    {t.fieldModalDefaultValue}
                  </label>
                  <DefaultValueInput
                    id={defaultValueId}
                    type={selectedType}
                    value={defaultValue.input}
                    onChange={(input) => {
                      setLocalError(null)
                      setDefaultValue((current) => ({ ...current, input }))
                    }}
                    t={t}
                    ratingMax={drafts.rating.max}
                    options={saved}
                    hasUnsavedOptions={drafts.select.options.length > 0 && saved.length === 0}
                    users={users}
                  />
                </div>
              )}
            </section>
          ) : null}
        </div>

        {mode === 'edit' && initialField && tableId ? (
          <PersonalDataField fieldId={initialField.id} tableId={tableId} />
        ) : null}
        {mode === 'edit' && initialField ? (
          <EmbeddingSettings fieldId={initialField.id} fieldType={initialField.type} />
        ) : null}

        {dependencyPreview?.error ? (
          <p role="alert" className="text-sm text-[var(--db-danger)]">
            {describeError(dependencyPreview.error)}
          </p>
        ) : waitingForImpact ? (
          <p role="status" className="text-sm text-[var(--db-text-muted)]">
            {t.loading}
          </p>
        ) : (
          <DependencyImpact impact={dependencyPreview?.data} />
        )}

        <div className="flex justify-end gap-2 border-t border-[var(--db-border-subtle)] pt-3">
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg border border-[var(--db-border)] px-3.5 py-2 text-sm font-medium transition-colors hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            {t.cancel}
          </button>
          <button
            type="submit"
            disabled={pending || merging || waitingForImpact || Boolean(dependencyPreview?.error)}
            className="rounded-lg bg-[var(--db-accent)] px-4 py-2 text-sm font-medium text-[var(--db-accent-text)] transition hover:bg-[var(--db-accent-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            {pending ? t.saving : mode === 'edit' ? t.save : t.create}
          </button>
        </div>
      </form>
    </Modal>
  )
}
