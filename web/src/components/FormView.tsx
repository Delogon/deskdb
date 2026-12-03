import {
  formatClipboardCell,
  type GridColumn,
  type GridUser,
  getSelectOptions,
  parseClipboardCell,
} from '@deskdb/grid'
import { ArrowDown, ArrowUp, CheckCircle2, GripVertical, Plus, Settings2, X } from 'lucide-react'
import {
  type CSSProperties,
  type DragEvent,
  type FormEvent,
  lazy,
  Suspense,
  useId,
  useMemo,
  useState,
} from 'react'
import { describe as describeError } from '../lib/api/errors'
import { dateTimeLocal } from '../lib/calendar'
import {
  accentPattern,
  accentText,
  conditionField,
  type FormCondition,
  type FormConditionOperator,
  type FormCover,
  type FormCoverHeight,
  type FormFieldPlan,
  type FormFieldSetting,
  type FormSettings,
  type FormTheme,
  formConditionOperators,
  formCoverHeights,
  formPlan,
  formThemes,
  requiredWithoutDefault,
  visibleFormPlan,
} from '../lib/formConditions'
import { fill, useI18n } from '../lib/i18n'

const RichTextEditor = lazy(() =>
  import('./RichTextEditor').then((module) => ({ default: module.RichTextEditor })),
)
const control =
  'w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] aria-invalid:border-[var(--db-danger)]'
const button =
  'inline-flex min-h-9 items-center gap-1.5 rounded-lg border border-[var(--db-border)] px-3 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-60'
const handle =
  'inline-flex size-9 cursor-grab items-center justify-center rounded-lg border border-[var(--db-border)] text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] active:cursor-grabbing'

export type DraftValue = string | boolean | string[] | File[]
type Draft = Record<string, DraftValue>

interface FormViewProps {
  name: string
  fields: readonly GridColumn[]
  settings?: FormSettings
  users?: readonly GridUser[]
  locked: boolean
  onConfigure: (settings: FormSettings) => Promise<void>
  /** Submits a response; without it the form can be read, not sent. */
  onCreate?: (values: Record<string, unknown>) => Promise<string>
  onUpload: (recordId: string, fieldId: string, file: File) => Promise<void>
}

interface FormFieldProps {
  field: GridColumn
  label: string
  help?: string
  required: boolean
  invalid?: boolean
  value?: DraftValue
  users?: readonly GridUser[]
  onChange: (value: DraftValue) => void
}

/** The form draft the editor edits; saving turns it into FormSettings. */
interface FormDraft {
  cover?: FormCover
  theme: FormTheme
  accent: string
  fields: FormFieldSetting[]
}

const coverHeights: Record<FormCoverHeight, string> = {
  small: 'h-24',
  medium: 'h-40',
  large: 'h-64',
}

/** formStyle applies the form's theme and accent to its card. */
function formStyle(theme: FormTheme, accent: string): CSSProperties {
  const style: Record<string, string> = {}
  if (theme === 'light' || theme === 'dark') style.colorScheme = theme
  if (accentPattern.test(accent)) {
    style['--db-accent'] = accent
    style['--db-accent-hover'] = accent
    style['--db-accent-text'] = accentText(accent)
    // The soft tint of the buttons follows the accent and the card's theme.
    style['--db-accent-soft'] = 'color-mix(in srgb, var(--db-accent) 12%, var(--db-surface))'
  }
  return style as CSSProperties
}

export function initialValue(field: GridColumn): DraftValue {
  const value = field.defaultValue
  if (field.type === 'checkbox') return typeof value === 'boolean' ? value : false
  if (field.type === 'attachment' || field.type === 'multiSelect') {
    return Array.isArray(value)
      ? value.filter((item): item is string => typeof item === 'string')
      : []
  }
  if (field.type === 'dateTime') return dateTimeLocal(value)
  if (
    field.type === 'singleSelect' ||
    field.type === 'collaborator' ||
    (field.type === 'longText' && field.options?.richText === true)
  )
    return typeof value === 'string' ? value : ''
  return formatClipboardCell(value, field)
}

export function writeValue(
  field: GridColumn,
  value: DraftValue,
  users?: readonly GridUser[],
): unknown {
  if (typeof value !== 'string') return value
  if (field.type === 'singleSelect' || field.type === 'collaborator') return value || null
  return parseClipboardCell(
    field.type === 'dateTime' && value ? new Date(value).toISOString() : value,
    field,
    users,
  )
}

export function FormField({
  field,
  label,
  help,
  required,
  invalid,
  value,
  users,
  onChange,
}: FormFieldProps) {
  const { t } = useI18n()
  const id = useId()
  const [richOpen, setRichOpen] = useState(false)
  const options = field.type === 'collaborator' ? (users ?? []) : getSelectOptions(field.options)
  const text = typeof value === 'string' ? value : ''
  const selected = Array.isArray(value)
    ? value.filter((item): item is string => typeof item === 'string')
    : []
  const describedBy = help ? `${id}-help` : undefined
  const labelText = (
    <>
      {label}
      {required ? (
        <span className="ml-1 text-[var(--db-danger)]" aria-hidden="true">
          *
        </span>
      ) : null}
    </>
  )

  if (field.type === 'multiSelect') {
    return (
      <fieldset aria-describedby={describedBy} aria-invalid={invalid} className="space-y-2">
        <legend className="text-sm font-medium">{labelText}</legend>
        {help ? (
          <p id={describedBy} className="text-xs text-[var(--db-text-muted)]">
            {help}
          </p>
        ) : null}
        <div className="flex flex-wrap gap-2">
          {options.map((option) => (
            <label
              key={option.id}
              className="flex items-center gap-1.5 rounded-md bg-[var(--db-surface-muted)] px-2 py-1 text-sm"
            >
              <input
                type="checkbox"
                checked={selected.includes(option.id)}
                onChange={(event) =>
                  onChange(
                    event.target.checked
                      ? [...selected, option.id]
                      : selected.filter((item) => item !== option.id),
                  )
                }
              />
              {option.name}
            </label>
          ))}
        </div>
      </fieldset>
    )
  }

  return (
    <div className="space-y-1.5">
      <label htmlFor={id} className="block text-sm font-medium">
        {labelText}
      </label>
      {help ? (
        <p id={describedBy} className="text-xs text-[var(--db-text-muted)]">
          {help}
        </p>
      ) : null}
      {field.type === 'attachment' ? (
        <input
          id={id}
          type="file"
          multiple
          className={control}
          aria-describedby={describedBy}
          onChange={(event) => onChange(Array.from(event.currentTarget.files ?? []))}
        />
      ) : field.type === 'checkbox' ? (
        <input
          id={id}
          type="checkbox"
          aria-describedby={describedBy}
          className="size-5 accent-[var(--db-accent)]"
          checked={Boolean(value)}
          onChange={(event) => onChange(event.target.checked)}
        />
      ) : field.type === 'singleSelect' || field.type === 'collaborator' ? (
        <select
          id={id}
          value={text}
          className={control}
          aria-describedby={describedBy}
          aria-invalid={invalid}
          required={required}
          onChange={(event) => onChange(event.target.value)}
        >
          <option value="">{t.gridBulkEmpty}</option>
          {options.map((option) => (
            <option key={option.id} value={option.id}>
              {option.name}
            </option>
          ))}
        </select>
      ) : field.type === 'longText' && field.options?.richText === true ? (
        richOpen ? (
          <Suspense fallback={<p role="status">{t.loading}</p>}>
            <RichTextEditor
              ariaLabel={label}
              value={text}
              saveLabel={t.save}
              cancelLabel={t.cancel}
              onCommit={(next) => {
                onChange(next ?? '')
                setRichOpen(false)
              }}
              onCancel={() => setRichOpen(false)}
            />
          </Suspense>
        ) : (
          <button
            id={id}
            type="button"
            className={`${control} min-h-20 text-left`}
            aria-describedby={describedBy}
            aria-invalid={invalid}
            onClick={() => setRichOpen(true)}
          >
            {formatClipboardCell(text, field) || t.gridDrawerEditRich}
          </button>
        )
      ) : field.type === 'longText' ? (
        <textarea
          id={id}
          rows={4}
          value={text}
          className={control}
          aria-describedby={describedBy}
          aria-invalid={invalid}
          required={required}
          onChange={(event) => onChange(event.target.value)}
        />
      ) : (
        <input
          id={id}
          type={
            field.type === 'dateTime'
              ? 'datetime-local'
              : field.type === 'date' || field.type === 'email' || field.type === 'url'
                ? field.type
                : 'text'
          }
          inputMode={
            field.type === 'number'
              ? 'decimal'
              : field.type === 'rating'
                ? 'numeric'
                : field.type === 'phone'
                  ? 'tel'
                  : undefined
          }
          step={field.type === 'dateTime' ? '0.001' : undefined}
          value={text}
          className={control}
          aria-describedby={describedBy}
          aria-invalid={invalid}
          required={required}
          onChange={(event) => onChange(event.target.value)}
        />
      )}
    </div>
  )
}

/** conditionLabel renders what a condition means, for the editor and the row. */
function useConditionWords() {
  const { t } = useI18n()
  return (condition: FormCondition, field?: GridColumn): string => {
    const operator = {
      is: t.formConditionIs,
      isNot: t.formConditionIsNot,
      isEmpty: t.formConditionIsEmpty,
      isNotEmpty: t.formConditionIsNotEmpty,
    }[condition.operator]
    if (condition.operator === 'isEmpty' || condition.operator === 'isNotEmpty') {
      return `${field?.name ?? ''} ${operator}`
    }
    let value = condition.value ?? ''
    if (field?.type === 'checkbox')
      value = value === 'true' ? t.formConditionTicked : t.formConditionUnticked
    if (field?.type === 'singleSelect' || field?.type === 'collaborator') {
      value = getSelectOptions(field.options).find((option) => option.id === value)?.name ?? value
    }
    return `${field?.name ?? ''} ${operator} ${value}`
  }
}

interface FormEditorProps {
  draft: FormDraft
  plan: FormFieldPlan<GridColumn>[]
  values: Record<string, unknown>
  busy: boolean
  onChange: (draft: FormDraft) => void
  onCancel: () => void
  onSubmit: (event: FormEvent) => void
}

/**
 * FormEditor configures the form. Fields are reordered by dragging their
 * handle or by pressing the arrow keys on it, and the same order is what the
 * form renders and the server keeps.
 */
function FormEditor({ draft, plan, values, busy, onChange, onCancel, onSubmit }: FormEditorProps) {
  const { t } = useI18n()
  const description = useConditionWords()
  const hintId = useId()
  const [dragging, setDragging] = useState<string>()
  const [target, setTarget] = useState<string>()
  const [announcement, setAnnouncement] = useState('')
  const visible = new Set(visibleFormPlan(plan, values).map((entry) => entry.field.id))
  const nameOf = (fieldId: string) =>
    plan.find((entry) => entry.field.id === fieldId)?.field.name ?? fieldId
  const fieldOf = (fieldId: string) => plan.find((entry) => entry.field.id === fieldId)?.field

  const update = (fieldId: string, changes: Partial<FormFieldSetting>) =>
    onChange({
      ...draft,
      fields: draft.fields.map((entry) =>
        entry.fieldId === fieldId ? { ...entry, ...changes } : entry,
      ),
    })

  const move = (from: number, to: number) => {
    const moved = draft.fields[from]
    if (from === to || !moved || to < 0 || to >= draft.fields.length) return
    const fields = [...draft.fields]
    fields.splice(from, 1)
    fields.splice(to, 0, moved)
    onChange({ ...draft, fields })
    setAnnouncement(
      fill(t.formMoved, { name: nameOf(moved.fieldId), position: to + 1, total: fields.length }),
    )
  }

  const drop = (event: DragEvent, index: number) => {
    event.preventDefault()
    if (!dragging) return
    const from = draft.fields.findIndex((entry) => entry.fieldId === dragging)
    if (from >= 0) move(from, index)
    setDragging(undefined)
    setTarget(undefined)
  }

  const controllers = (fieldId: string) =>
    plan.filter(
      (entry) => entry.field.id !== fieldId && !entry.setting.hidden && conditionField(entry.field),
    )

  return (
    <form onSubmit={onSubmit} className="space-y-5">
      <p id={hintId} className="text-xs text-[var(--db-text-muted)]">
        {t.formReorderHint}
      </p>
      <p aria-live="polite" className="sr-only">
        {announcement}
      </p>

      <fieldset className="space-y-3 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface)] p-4">
        <legend className="px-1 text-sm font-semibold">{t.formSettings}</legend>
        <label className="block text-sm">
          {t.formTheme}
          <select
            className={control}
            value={draft.theme}
            onChange={(event) => onChange({ ...draft, theme: event.target.value as FormTheme })}
          >
            {formThemes.map((theme) => (
              <option key={theme} value={theme}>
                {theme === 'light'
                  ? t.formThemeLight
                  : theme === 'dark'
                    ? t.formThemeDark
                    : t.formThemeAuto}
              </option>
            ))}
          </select>
        </label>
        <div className="flex flex-wrap items-end gap-3">
          <label className="text-sm">
            {t.formAccent}
            <input
              type="color"
              className="mt-1 block h-9 w-16 cursor-pointer rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)]"
              value={accentPattern.test(draft.accent) ? draft.accent : '#2457e6'}
              onChange={(event) => onChange({ ...draft, accent: event.target.value })}
            />
          </label>
          <button
            type="button"
            className={button}
            disabled={!draft.accent}
            onClick={() => onChange({ ...draft, accent: '' })}
          >
            {t.formAccentClear}
          </button>
        </div>
        <label className="block text-sm">
          {t.formCover}
          <input
            type="url"
            className={control}
            placeholder="https://example.org/cover.jpg"
            value={draft.cover?.imageUrl ?? ''}
            onChange={(event) =>
              onChange({
                ...draft,
                cover: { ...draft.cover, imageUrl: event.target.value },
              })
            }
          />
        </label>
        <label className="block text-sm">
          {t.formCoverHeight}
          <select
            className={control}
            value={draft.cover?.height ?? 'medium'}
            onChange={(event) =>
              onChange({
                ...draft,
                cover: { ...draft.cover, height: event.target.value as FormCoverHeight },
              })
            }
          >
            {formCoverHeights.map((height) => (
              <option key={height} value={height}>
                {height === 'small'
                  ? t.formCoverSmall
                  : height === 'large'
                    ? t.formCoverLarge
                    : t.formCoverMedium}
              </option>
            ))}
          </select>
        </label>
        {draft.cover?.imageUrl?.trim() ? (
          <img
            src={draft.cover.imageUrl.trim()}
            alt=""
            className={`${coverHeights[draft.cover.height ?? 'medium']} w-full rounded-lg border border-[var(--db-border)] object-cover`}
            onError={(event) => {
              event.currentTarget.style.display = 'none'
            }}
          />
        ) : null}
      </fieldset>

      <ol className="space-y-3">
        {draft.fields.map((setting, index) => {
          const field = fieldOf(setting.fieldId)
          if (!field) return null
          const fixed = requiredWithoutDefault(field)
          const hiddenByCondition = !setting.hidden && !visible.has(field.id)
          const condition = setting.conditions?.[0]
          const decider = condition ? fieldOf(condition.fieldId) : undefined
          const valueId = `${setting.fieldId}-condition-value`
          return (
            <li
              key={setting.fieldId}
              onDragOver={(event) => {
                if (!dragging || dragging === setting.fieldId) return
                event.preventDefault()
                setTarget(setting.fieldId)
              }}
              onDragLeave={() =>
                setTarget((current) => (current === setting.fieldId ? undefined : current))
              }
              onDrop={(event) => drop(event, index)}
              className={`space-y-3 rounded-xl border bg-[var(--db-surface)] p-3 ${
                target === setting.fieldId
                  ? 'border-[var(--db-accent)] ring-2 ring-[var(--db-accent)]'
                  : 'border-[var(--db-border)]'
              } ${setting.hidden ? 'opacity-70' : ''}`}
            >
              <fieldset className="min-w-0 space-y-3">
                <legend className="px-1 text-sm font-medium">{field.name}</legend>
                <div className="flex flex-wrap items-center gap-2">
                  <button
                    type="button"
                    draggable
                    className={handle}
                    aria-label={fill(t.formReorder, { name: field.name })}
                    aria-describedby={hintId}
                    onDragStart={(event) => {
                      event.dataTransfer.effectAllowed = 'move'
                      event.dataTransfer.setData('text/plain', setting.fieldId)
                      setDragging(setting.fieldId)
                    }}
                    onDragEnd={() => {
                      setDragging(undefined)
                      setTarget(undefined)
                    }}
                    onKeyDown={(event) => {
                      if (event.key === 'ArrowUp') {
                        event.preventDefault()
                        move(index, index - 1)
                      } else if (event.key === 'ArrowDown') {
                        event.preventDefault()
                        move(index, index + 1)
                      } else if (event.key === 'Home') {
                        event.preventDefault()
                        move(index, 0)
                      } else if (event.key === 'End') {
                        event.preventDefault()
                        move(index, draft.fields.length - 1)
                      }
                    }}
                  >
                    <GripVertical size={16} aria-hidden="true" />
                  </button>
                  <span className="text-xs text-[var(--db-text-muted)]">
                    {index + 1}/{draft.fields.length}
                  </span>
                  <button
                    type="button"
                    className={button}
                    aria-label={fill(t.formMoveUp, { name: field.name })}
                    disabled={index === 0}
                    onClick={() => move(index, index - 1)}
                  >
                    <ArrowUp size={15} aria-hidden="true" />
                  </button>
                  <button
                    type="button"
                    className={button}
                    aria-label={fill(t.formMoveDown, { name: field.name })}
                    disabled={index === draft.fields.length - 1}
                    onClick={() => move(index, index + 1)}
                  >
                    <ArrowDown size={15} aria-hidden="true" />
                  </button>
                </div>

                <div className="flex flex-wrap items-center gap-3">
                  <label className="flex items-center gap-2 text-sm">
                    <input
                      type="checkbox"
                      checked={!setting.hidden}
                      disabled={fixed}
                      onChange={(event) =>
                        update(field.id, {
                          hidden: !event.target.checked,
                          required: event.target.checked ? setting.required : false,
                        })
                      }
                    />
                    {t.formShown}
                  </label>
                  {setting.hidden ? (
                    <span className="rounded-md bg-[var(--db-surface-muted)] px-2 py-0.5 text-xs">
                      {t.formHiddenField}
                    </span>
                  ) : hiddenByCondition ? (
                    <span className="rounded-md bg-[var(--db-surface-muted)] px-2 py-0.5 text-xs">
                      {t.formHiddenByCondition}
                    </span>
                  ) : null}
                  {field.type !== 'attachment' ? (
                    <label className="flex items-center gap-2 text-sm">
                      <input
                        type="checkbox"
                        checked={Boolean(field.required || setting.required)}
                        disabled={Boolean(field.required) || Boolean(setting.hidden)}
                        onChange={(event) => update(field.id, { required: event.target.checked })}
                      />
                      {t.formRequired}
                    </label>
                  ) : null}
                </div>

                <label className="block text-xs">
                  {t.formLabel}
                  <input
                    className={control}
                    maxLength={120}
                    placeholder={field.name}
                    value={setting.label ?? ''}
                    onChange={(event) => update(field.id, { label: event.target.value })}
                  />
                </label>
                <label className="block text-xs">
                  {t.formHelp}
                  <input
                    className={control}
                    maxLength={1000}
                    placeholder={field.description}
                    value={setting.help ?? ''}
                    onChange={(event) => update(field.id, { help: event.target.value })}
                  />
                </label>

                <fieldset className="space-y-2 rounded-lg border border-dashed border-[var(--db-border)] p-3">
                  <legend className="px-1 text-xs font-medium">{t.formCondition}</legend>
                  {condition ? (
                    <div className="space-y-2">
                      {decider ? (
                        <p className="text-xs text-[var(--db-text-muted)]">
                          {fill(t.formConditionSummary, {
                            condition: description(condition, decider),
                          })}
                        </p>
                      ) : null}
                      <label className="block text-xs">
                        {t.formConditionField}
                        <select
                          className={control}
                          value={condition.fieldId}
                          onChange={(event) =>
                            update(field.id, {
                              conditions: [
                                {
                                  fieldId: event.target.value,
                                  operator: 'isNotEmpty' as FormConditionOperator,
                                },
                              ],
                            })
                          }
                        >
                          {controllers(field.id).map((entry) => (
                            <option key={entry.field.id} value={entry.field.id}>
                              {entry.field.name}
                            </option>
                          ))}
                        </select>
                      </label>
                      <label className="block text-xs">
                        {t.formConditionOperator}
                        <select
                          className={control}
                          value={condition.operator}
                          onChange={(event) =>
                            update(field.id, {
                              conditions: [
                                {
                                  ...condition,
                                  operator: event.target.value as FormConditionOperator,
                                },
                              ],
                            })
                          }
                        >
                          {formConditionOperators.map((operator) => (
                            <option key={operator} value={operator}>
                              {operator === 'is'
                                ? t.formConditionIs
                                : operator === 'isNot'
                                  ? t.formConditionIsNot
                                  : operator === 'isEmpty'
                                    ? t.formConditionIsEmpty
                                    : t.formConditionIsNotEmpty}
                            </option>
                          ))}
                        </select>
                      </label>
                      {condition.operator === 'is' || condition.operator === 'isNot' ? (
                        <>
                          <label htmlFor={valueId} className="block text-xs">
                            {t.formConditionValue}
                          </label>
                          {decider?.type === 'checkbox' ? (
                            <select
                              id={valueId}
                              className={control}
                              value={condition.value ?? 'true'}
                              onChange={(event) =>
                                update(field.id, {
                                  conditions: [{ ...condition, value: event.target.value }],
                                })
                              }
                            >
                              <option value="true">{t.formConditionTicked}</option>
                              <option value="false">{t.formConditionUnticked}</option>
                            </select>
                          ) : decider?.type === 'singleSelect' ||
                            decider?.type === 'collaborator' ? (
                            <select
                              id={valueId}
                              className={control}
                              value={condition.value ?? ''}
                              onChange={(event) =>
                                update(field.id, {
                                  conditions: [{ ...condition, value: event.target.value }],
                                })
                              }
                            >
                              <option value="">{t.gridBulkEmpty}</option>
                              {(decider.type === 'collaborator'
                                ? []
                                : getSelectOptions(decider.options)
                              ).map((option) => (
                                <option key={option.id} value={option.id}>
                                  {option.name}
                                </option>
                              ))}
                            </select>
                          ) : (
                            <input
                              id={valueId}
                              className={control}
                              maxLength={200}
                              inputMode={
                                decider?.type === 'number' || decider?.type === 'rating'
                                  ? 'decimal'
                                  : undefined
                              }
                              value={condition.value ?? ''}
                              onChange={(event) =>
                                update(field.id, {
                                  conditions: [{ ...condition, value: event.target.value }],
                                })
                              }
                            />
                          )}
                        </>
                      ) : null}
                      <button
                        type="button"
                        className={button}
                        onClick={() => update(field.id, { conditions: undefined })}
                      >
                        <X size={14} aria-hidden="true" />
                        {t.formConditionRemove}
                      </button>
                    </div>
                  ) : (
                    <div className="space-y-2">
                      <button
                        type="button"
                        className={button}
                        disabled={fixed || !controllers(field.id).length}
                        onClick={() => {
                          const first = controllers(field.id)[0]
                          if (!first) return
                          update(field.id, {
                            conditions: [{ fieldId: first.field.id, operator: 'isNotEmpty' }],
                          })
                        }}
                      >
                        <Plus size={14} aria-hidden="true" />
                        {t.formConditionAdd}
                      </button>
                      {!controllers(field.id).length ? (
                        <p className="text-xs text-[var(--db-text-muted)]">{t.formConditionNone}</p>
                      ) : null}
                    </div>
                  )}
                </fieldset>
              </fieldset>
            </li>
          )
        })}
      </ol>

      <div className="flex flex-wrap gap-2">
        <button
          type="submit"
          className={`${button} border-[var(--db-accent)] bg-[var(--db-accent-soft)]`}
          disabled={busy}
        >
          {busy ? t.saving : t.save}
        </button>
        <button type="button" className={button} disabled={busy} onClick={onCancel}>
          {t.cancel}
        </button>
      </div>
    </form>
  )
}

interface PendingFile {
  fieldId: string
  file: File
}

interface PendingSubmission {
  id: string
  files: PendingFile[]
}

export function FormView({
  name,
  fields,
  settings,
  users,
  locked,
  onConfigure,
  onCreate,
  onUpload,
}: FormViewProps) {
  const { t } = useI18n()
  const plan = useMemo(() => formPlan(fields, settings), [fields, settings])
  const [builder, setBuilder] = useState<FormDraft>()
  const [draft, setDraft] = useState<Draft>({})
  const [invalid, setInvalid] = useState<Set<string>>(new Set())
  const [busy, setBusy] = useState(false)
  const [done, setDone] = useState(false)
  const [pending, setPending] = useState<PendingSubmission>()
  const [error, setError] = useState<string>()

  // While the editor is open its badges and decider choices follow the draft,
  // not the saved form, so a condition shows its effect before it is saved.
  const editorPlan = useMemo(
    () => (builder ? formPlan(fields, { fields: builder.fields }) : plan),
    [builder, fields, plan],
  )

  // The values the form holds right now, defaults included, so the preview
  // hides exactly the fields the server would refuse to store.
  const values = useMemo(() => {
    const out: Record<string, unknown> = {}
    for (const entry of plan) {
      out[entry.field.id] = draft[entry.field.id] ?? initialValue(entry.field)
    }
    return out
  }, [plan, draft])
  const shown = visibleFormPlan(plan, values)
  const theme = settings?.theme ?? 'auto'
  const accent = settings?.accent ?? ''

  const startEditing = () => {
    const entries = formPlan(fields, settings)
    setError(undefined)
    setBuilder({
      cover: settings?.cover,
      theme: settings?.theme ?? 'auto',
      accent: settings?.accent ?? '',
      fields: entries.map((entry) => ({ ...entry.setting })),
    })
  }

  const saveSettings = async (event: FormEvent) => {
    event.preventDefault()
    if (busy || locked || !builder) return
    setBusy(true)
    setError(undefined)
    try {
      const cover = builder.cover?.imageUrl?.trim()
        ? { ...builder.cover, imageUrl: builder.cover.imageUrl.trim() }
        : undefined
      await onConfigure({
        ...(cover ? { cover } : {}),
        ...(builder.theme !== 'auto' ? { theme: builder.theme } : {}),
        ...(accentPattern.test(builder.accent) ? { accent: builder.accent } : {}),
        fields: builder.fields,
      })
      setBuilder(undefined)
    } catch (error) {
      setError(describeError(error))
    } finally {
      setBusy(false)
    }
  }

  const finishUploads = async (submission: PendingSubmission) => {
    const remaining: PendingFile[] = []
    const errors: string[] = []
    for (const entry of submission.files) {
      try {
        await onUpload(submission.id, entry.fieldId, entry.file)
      } catch (error) {
        remaining.push(entry)
        errors.push(describeError(error))
      }
    }
    if (remaining.length) {
      setPending({ ...submission, files: remaining })
      setError(errors.join('\n'))
    } else {
      setPending(undefined)
      setDone(true)
    }
  }

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    if (busy) return
    setBusy(true)
    setError(undefined)
    setInvalid(new Set())
    try {
      if (pending) {
        await finishUploads(pending)
        return
      }
      const values: Record<string, unknown> = {}
      const files: PendingFile[] = []
      const invalid = new Set<string>()
      // Only the fields the form shows are submitted: a hidden field holds no
      // value the respondent could have entered.
      for (const { field, setting } of shown) {
        const input = draft[field.id] ?? initialValue(field)
        if (field.type === 'attachment') {
          if (Array.isArray(input))
            for (const file of input)
              if (file instanceof File) files.push({ fieldId: field.id, file })
          continue
        }
        try {
          const value = writeValue(field, input, users)
          const empty =
            value == null ||
            (typeof value === 'string' && !value.trim()) ||
            (Array.isArray(value) && value.length === 0)
          if (empty && (field.required || setting.required) && field.defaultValue == null) {
            invalid.add(field.id)
          } else if (!empty) {
            values[field.id] = value
          }
        } catch {
          invalid.add(field.id)
        }
      }
      if (invalid.size) {
        setInvalid(invalid)
        setError(t.formFixFields)
        return
      }
      if (!onCreate) return
      await finishUploads({ id: await onCreate(values), files })
    } catch (error) {
      setError(describeError(error))
    } finally {
      setBusy(false)
    }
  }

  const cover = settings?.cover

  return (
    <section
      aria-label={name}
      className="h-full overflow-auto bg-[var(--db-surface-subtle)] px-4 py-6"
    >
      <div className="mx-auto max-w-xl space-y-4">
        {error ? (
          <p role="alert" className="whitespace-pre-line text-sm text-[var(--db-danger)]">
            {error}
          </p>
        ) : null}
        {builder && !locked ? (
          <FormEditor
            draft={builder}
            plan={editorPlan}
            values={values}
            busy={busy}
            onChange={setBuilder}
            onCancel={() => {
              setBuilder(undefined)
              setError(undefined)
            }}
            onSubmit={saveSettings}
          />
        ) : done ? (
          <div className="space-y-3 rounded-2xl border border-[var(--db-border)] bg-[var(--db-surface)] p-5 shadow-xs sm:p-7">
            <p className="flex items-center gap-2 text-sm font-medium">
              <CheckCircle2 size={18} aria-hidden="true" />
              {t.formSubmitted}
            </p>
            <button
              type="button"
              className={button}
              onClick={() => {
                setDone(false)
                setDraft({})
              }}
            >
              {t.formSubmitAnother}
            </button>
          </div>
        ) : (
          <div
            className="overflow-hidden rounded-2xl border border-[var(--db-border)] bg-[var(--db-surface)] shadow-xs"
            style={formStyle(theme, accent)}
          >
            {cover?.imageUrl ? (
              <img
                src={cover.imageUrl}
                alt=""
                className={`${coverHeights[cover.height ?? 'medium']} w-full object-cover`}
              />
            ) : null}
            <div className="p-5 sm:p-7">
              <div className="mb-5 flex flex-wrap items-center justify-between gap-2">
                <h1 className="text-xl font-semibold">{name}</h1>
                {!locked && !pending ? (
                  <button type="button" className={button} disabled={busy} onClick={startEditing}>
                    <Settings2 size={15} aria-hidden="true" />
                    {t.formConfigure}
                  </button>
                ) : null}
              </div>
              {shown.length ? (
                <form onSubmit={submit} className="space-y-5">
                  {!pending
                    ? shown.map(({ field, setting }) => (
                        <FormField
                          key={field.id}
                          field={field}
                          label={setting.label || field.name}
                          help={setting.help || field.description}
                          required={Boolean(setting.required || field.required)}
                          invalid={invalid.has(field.id)}
                          users={users}
                          value={draft[field.id] ?? initialValue(field)}
                          onChange={(value) =>
                            setDraft((current) => ({ ...current, [field.id]: value }))
                          }
                        />
                      ))
                    : null}
                  <button
                    type="submit"
                    className={`${button} border-[var(--db-accent)] bg-[var(--db-accent-soft)]`}
                    disabled={busy || !onCreate}
                  >
                    {busy ? t.saving : pending ? t.formRetryUploads : t.formSubmit}
                  </button>
                </form>
              ) : (
                <p className="flex items-center gap-2 text-sm text-[var(--db-text-muted)]">
                  {t.formNoFields}
                </p>
              )}
            </div>
          </div>
        )}
      </div>
    </section>
  )
}
