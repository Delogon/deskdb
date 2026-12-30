import type { GridColumn } from '@deskdb/grid'
import { useQuery } from '@tanstack/react-query'
import { type FormEvent, useEffect, useMemo, useRef, useState } from 'react'
import {
  conditionValue,
  type DraftValue,
  FormField,
  focusFirstInvalid,
  initialValue,
  writeValue,
} from '../components/form/FormField'
import { ApiError, GENERIC_ERROR, OFFLINE, unwrap, unwrapEmpty } from '../lib/api/errors'
import { getPublishedForm, submitPublishedForm } from '../lib/api/generated'
import { useSignIn } from '../lib/api/queries'
import { type FormCondition, visibleFormPlan } from '../lib/formConditions'
import { useI18n } from '../lib/i18n'

export function PublicFormPage({ token }: { token: string }) {
  // What the server answers is read afresh each time the page opens.
  const contract = useQuery({
    queryKey: ['public-form', token],
    queryFn: () => unwrap(getPublishedForm({ path: { token }, cache: 'no-store' })),
    retry: false,
    staleTime: 0,
    gcTime: 0,
  })
  const form = contract.data
  // Set by what the page learns later: a submission, or a refusal of it.
  const [outcome, setOutcome] = useState<'signin' | 'closed' | 'done'>()
  const [values, setValues] = useState<Record<string, DraftValue>>({})
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const signIn = useSignIn()
  const { t } = useI18n()
  const [invalid, setInvalid] = useState<ReadonlySet<string>>(new Set())
  const formRef = useRef<HTMLFormElement>(null)

  useEffect(() => {
    if (invalid.size && formRef.current) focusFirstInvalid(formRef.current)
  }, [invalid])
  let status: 'loading' | 'signin' | 'closed' | 'ready' | 'done' = 'loading'
  if (outcome) status = outcome
  else if (contract.error) {
    status = contract.error instanceof ApiError && contract.error.unauthorized ? 'signin' : 'closed'
  } else if (form) status = 'ready'
  useEffect(() => {
    if (!form) return
    setValues(
      Object.fromEntries(
        (form.fields ?? []).map((f) => [
          f.fieldId,
          initialValue({
            id: f.fieldId,
            name: f.label,
            type: f.type,
            defaultValue: f.default,
            options: f.options as Record<string, unknown> | undefined,
          }),
        ]),
      ),
    )
  }, [form])
  const plan = useMemo(
    () =>
      (form?.fields ?? []).map((f) => ({
        field: {
          id: f.fieldId,
          name: f.label,
          type: f.type,
          description: f.help,
          defaultValue: f.default,
          options: f.options as Record<string, unknown> | undefined,
        } as GridColumn,
        setting: {
          fieldId: f.fieldId,
          label: f.label,
          help: f.help,
          required: f.required,
          hidden: f.hidden,
          // The server's operators are text; the page knows which it understands.
          conditions: (f.conditions ?? undefined) as FormCondition[] | undefined,
        },
      })),
    [form],
  )
  const visible = visibleFormPlan(
    plan,
    Object.fromEntries(
      plan.map(({ field }) => [field.id, conditionValue(field, values[field.id] ?? '')]),
    ),
  )
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (busy) return
    setBusy(true)
    setError('')
    const payload: Record<string, unknown> = {}
    const wrong = new Set<string>()
    for (const { field } of visible) {
      if (field.type === 'attachment') continue
      try {
        payload[field.id] = writeValue(field, values[field.id] ?? '')
      } catch {
        wrong.add(field.id)
      }
    }
    setInvalid(wrong)
    if (wrong.size) {
      setError(t.formFixFields)
      setBusy(false)
      return
    }
    try {
      await unwrapEmpty(submitPublishedForm({ path: { token }, body: { values: payload } }))
      setOutcome('done')
    } catch (problem) {
      if (problem instanceof ApiError && problem.unauthorized) setOutcome('signin')
      else if (problem instanceof ApiError && problem.notFound) setOutcome('closed')
      else if (problem instanceof ApiError && problem.status !== OFFLINE) {
        setError(
          problem.message && problem.message !== GENERIC_ERROR
            ? problem.message
            : t.publicFormSubmitFailed,
        )
      } else setError(t.publicFormSubmitRetry)
    } finally {
      setBusy(false)
    }
  }
  const login = async (e: FormEvent) => {
    e.preventDefault()
    setError('')
    try {
      const result = await signIn.mutateAsync({ email: email.trim(), password })
      if (!result.session) {
        // The account has a second factor: finish signing in on the sign-in page.
        window.location.assign('/sign-in?step=second-factor')
        return
      }
      setOutcome(undefined)
      await contract.refetch()
    } catch {
      setError(t.publicFormSignInFailed)
    }
  }
  return (
    <main className="mx-auto max-w-xl p-6">
      {status === 'loading' && <p>{t.loading}</p>}
      {status === 'closed' && <p>{t.publicFormClosed}</p>}
      {status === 'done' && <p>{t.publicFormThanks}</p>}
      {status === 'signin' && (
        <form onSubmit={login} className="space-y-4">
          <h1>{t.publicFormSignInTitle}</h1>
          <label>
            {t.email}{' '}
            <input
              className="border p-2"
              type="email"
              required
              value={email}
              onChange={(e) => setEmail(e.target.value)}
            />
          </label>
          <label>
            {t.password}{' '}
            <input
              className="border p-2"
              type="password"
              required
              value={password}
              onChange={(e) => setPassword(e.target.value)}
            />
          </label>
          <button type="submit">{t.signIn}</button>
        </form>
      )}
      {status === 'ready' && form && (
        <form
          ref={formRef}
          onSubmit={submit}
          className="space-y-5"
          style={form.accent ? ({ '--db-accent': form.accent } as React.CSSProperties) : undefined}
        >
          {form.cover?.imageUrl && (
            <img src={form.cover.imageUrl} alt="" className="w-full max-h-48 object-cover" />
          )}
          <h1 className="text-2xl font-semibold">{form.name}</h1>
          {visible.map(({ field, setting }) =>
            field.type === 'attachment' ? (
              <p key={field.id}>{t.publicFormUploadsUnavailable}</p>
            ) : field.type === 'collaborator' ? (
              <label key={field.id} className="block space-y-1">
                <span>
                  {setting.label || field.name} {t.publicFormUserIdSuffix}
                </span>
                {setting.help && <span className="block text-sm">{setting.help}</span>}
                <input
                  className="block w-full rounded border p-2"
                  value={typeof values[field.id] === 'string' ? (values[field.id] as string) : ''}
                  required={Boolean(setting.required && field.defaultValue == null)}
                  onChange={(e) => setValues((prev) => ({ ...prev, [field.id]: e.target.value }))}
                />
              </label>
            ) : (
              <FormField
                key={field.id}
                field={field}
                label={setting.label || field.name}
                help={setting.help}
                required={Boolean(setting.required && field.defaultValue == null)}
                invalid={invalid.has(field.id)}
                value={values[field.id]}
                onChange={(value) => setValues((prev) => ({ ...prev, [field.id]: value }))}
              />
            ),
          )}
          <button
            className="rounded bg-[var(--db-accent)] px-4 py-2 text-white"
            type="submit"
            disabled={busy}
          >
            {t.publicFormSubmit}
          </button>
        </form>
      )}
      {error && <p role="alert">{error}</p>}
    </main>
  )
}
