import type { GridColumn } from '@deskdb/grid'
import { type FormEvent, useCallback, useEffect, useMemo, useState } from 'react'
import { type DraftValue, FormField, initialValue, writeValue } from '../components/FormView'
import { useSignIn } from '../lib/api/queries'
import { type FormCondition, type FormCover, visibleFormPlan } from '../lib/formConditions'

type Field = {
  fieldId: string
  type: string
  label: string
  help?: string
  required: boolean
  hidden?: boolean
  conditions?: FormCondition[]
  default?: unknown
  options?: Record<string, unknown>
}
type Contract = {
  name: string
  fields: Field[]
  cover?: FormCover
  theme?: string
  accent?: string
}

export function PublicFormPage({ token }: { token: string }) {
  const [form, setForm] = useState<Contract>()
  const [status, setStatus] = useState<'loading' | 'signin' | 'closed' | 'ready' | 'done'>(
    'loading',
  )
  const [values, setValues] = useState<Record<string, DraftValue>>({})
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const signIn = useSignIn()
  const load = useCallback(async () => {
    const response = await fetch(`/api/v1/forms/${encodeURIComponent(token)}`, {
      credentials: 'same-origin',
      cache: 'no-store',
    })
    if (response.status === 401) {
      setStatus('signin')
      return
    }
    if (!response.ok) {
      setStatus('closed')
      return
    }
    const data = (await response.json()) as Contract
    setForm(data)
    setValues(
      Object.fromEntries(
        data.fields.map((f) => [
          f.fieldId,
          initialValue({
            id: f.fieldId,
            name: f.label,
            type: f.type,
            defaultValue: f.default,
            options: f.options,
          }),
        ]),
      ),
    )
    setStatus('ready')
  }, [token])
  useEffect(() => {
    void load().catch(() => setStatus('closed'))
  }, [load])
  const plan = useMemo(
    () =>
      (form?.fields ?? []).map((f) => ({
        field: {
          id: f.fieldId,
          name: f.label,
          type: f.type,
          description: f.help,
          defaultValue: f.default,
          options: f.options,
        } as GridColumn,
        setting: {
          fieldId: f.fieldId,
          label: f.label,
          help: f.help,
          required: f.required,
          hidden: f.hidden,
          conditions: f.conditions,
        },
      })),
    [form],
  )
  const visible = visibleFormPlan(plan, values)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (busy) return
    setBusy(true)
    setError('')
    try {
      const payload = Object.fromEntries(
        visible
          .filter(({ field }) => field.type !== 'attachment')
          .map(({ field }) => [field.id, writeValue(field, values[field.id] ?? '')]),
      )
      const response = await fetch(`/api/v1/forms/${encodeURIComponent(token)}/responses`, {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ values: payload }),
      })
      if (response.status === 401) {
        setStatus('signin')
        return
      }
      if (response.status === 404) {
        setStatus('closed')
        return
      }
      if (!response.ok) {
        const problem = await response.json()
        setError(problem.detail || 'Could not submit the form.')
        return
      }
      setStatus('done')
    } catch {
      setError('Could not submit the form. Please try again.')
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
      await load()
    } catch {
      setError('Could not sign in.')
    }
  }
  return (
    <main className="mx-auto max-w-xl p-6">
      {status === 'loading' && <p>Loading…</p>}
      {status === 'closed' && <p>This form is closed or no longer available.</p>}
      {status === 'done' && <p>Thank you. Your response has been submitted.</p>}
      {status === 'signin' && (
        <form onSubmit={login} className="space-y-4">
          <h1>Sign in to complete this form</h1>
          <label>
            Email{' '}
            <input
              className="border p-2"
              type="email"
              required
              value={email}
              onChange={(e) => setEmail(e.target.value)}
            />
          </label>
          <label>
            Password{' '}
            <input
              className="border p-2"
              type="password"
              required
              value={password}
              onChange={(e) => setPassword(e.target.value)}
            />
          </label>
          <button type="submit">Sign in</button>
        </form>
      )}
      {status === 'ready' && form && (
        <form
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
              <p key={field.id}>File uploads are not available on public forms.</p>
            ) : field.type === 'collaborator' ? (
              <label key={field.id} className="block space-y-1">
                <span>{setting.label || field.name} (user ID)</span>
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
            Submit
          </button>
        </form>
      )}
      {error && <p role="alert">{error}</p>}
    </main>
  )
}
