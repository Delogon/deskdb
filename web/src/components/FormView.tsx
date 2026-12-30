import { type GridColumn, type GridUser, inputNumberText } from '@deskdb/grid'
import { CheckCircle2, Settings2 } from 'lucide-react'
import { type CSSProperties, type FormEvent, useEffect, useMemo, useRef, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import {
  accentPattern,
  accentText,
  type FormSettings,
  type FormTheme,
  formPlan,
  visibleFormPlan,
} from '../lib/formConditions'
import { useI18n } from '../lib/i18n'
import { coverHeights, type FormDraft, FormEditor } from './form/FormEditor'
import {
  conditionValue,
  type Draft,
  FormField,
  focusFirstInvalid,
  initialValue,
  writeValue,
} from './form/FormField'
import { button } from './form/styles'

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

type Settings = NonNullable<FormSettings['fields']>

/** Rewrites the values of conditions that compare a number field. */
function withNumberConditions(
  fields: readonly GridColumn[],
  settings: Settings,
  rewrite: (value: string, field: GridColumn) => string,
): Settings {
  return settings.map((setting) =>
    setting.conditions
      ? {
          ...setting,
          conditions: setting.conditions.map((condition) => {
            const field = fields.find((candidate) => candidate.id === condition.fieldId)
            return field?.type === 'number' && condition.value
              ? { ...condition, value: rewrite(condition.value, field) }
              : condition
          }),
        }
      : setting,
  )
}

// The editor holds a compared number as the person types it, "0,5"; the form
// is saved, and previewed, with the machine form the server compares.
const asTyped = (fields: readonly GridColumn[], settings: Settings) =>
  withNumberConditions(fields, settings, (value) => inputNumberText(value))
const inMachineForm = (fields: readonly GridColumn[], settings: Settings) =>
  withNumberConditions(fields, settings, (value, field) => String(conditionValue(field, value)))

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
  const formRef = useRef<HTMLFormElement>(null)

  // The fields are marked after the render that follows a refused submission.
  useEffect(() => {
    if (invalid.size && formRef.current) focusFirstInvalid(formRef.current)
  }, [invalid])

  // While the editor is open its badges and decider choices follow the draft,
  // not the saved form, so a condition shows its effect before it is saved.
  const editorPlan = useMemo(
    () => (builder ? formPlan(fields, { fields: inMachineForm(fields, builder.fields) }) : plan),
    [builder, fields, plan],
  )

  // The values the form holds right now, defaults included, so the preview
  // hides exactly the fields the server would refuse to store.
  const values = useMemo(() => {
    const out: Record<string, unknown> = {}
    for (const entry of plan) {
      out[entry.field.id] = conditionValue(
        entry.field,
        draft[entry.field.id] ?? initialValue(entry.field),
      )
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
      fields: asTyped(
        fields,
        entries.map((entry) => ({ ...entry.setting })),
      ),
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
        fields: inMachineForm(fields, builder.fields),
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
                <form ref={formRef} onSubmit={submit} className="space-y-5">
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
