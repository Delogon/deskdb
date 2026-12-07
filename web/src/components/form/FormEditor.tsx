import { type GridColumn, getSelectOptions } from '@deskdb/grid'
import { ArrowDown, ArrowUp, GripVertical, Plus, X } from 'lucide-react'
import { type DragEvent, type FormEvent, useId, useState } from 'react'
import {
  accentPattern,
  conditionField,
  type FormCondition,
  type FormConditionOperator,
  type FormCover,
  type FormCoverHeight,
  type FormFieldPlan,
  type FormFieldSetting,
  type FormTheme,
  formConditionOperators,
  formCoverHeights,
  formThemes,
  requiredWithoutDefault,
  visibleFormPlan,
} from '../../lib/formConditions'
import { fill, useI18n } from '../../lib/i18n'
import { button, control, handle } from './styles'

export interface FormDraft {
  cover?: FormCover
  theme: FormTheme
  accent: string
  fields: FormFieldSetting[]
}

export const coverHeights: Record<FormCoverHeight, string> = {
  small: 'h-24',
  medium: 'h-40',
  large: 'h-64',
}

export function useConditionWords() {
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

export interface FormEditorProps {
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
export function FormEditor({
  draft,
  plan,
  values,
  busy,
  onChange,
  onCancel,
  onSubmit,
}: FormEditorProps) {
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
