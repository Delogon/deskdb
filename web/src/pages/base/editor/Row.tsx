// A property of a form: its label, its control, its help and its problems.
import { cloneElement, type ReactElement, type ReactNode, useId } from 'react'
import type { PageProblem } from '../../../lib/api/pages'

type Control = { id?: string; 'aria-describedby'?: string; 'aria-invalid'?: boolean }

export function Problems({ id, list }: { id?: string; list: readonly PageProblem[] }) {
  if (list.length === 0) return null
  return (
    <div id={id} className="mt-1 space-y-0.5 text-xs text-[var(--db-danger)]">
      {list.map((problem) => (
        <p key={`${problem.path}:${problem.code}:${problem.message}`} className="break-words">
          {problem.message}
        </p>
      ))}
    </div>
  )
}

/** A label above one control. */
export function Row({
  label,
  help,
  problems = [],
  children,
}: {
  label: ReactNode
  help?: string
  problems?: readonly PageProblem[]
  children: ReactElement<Control>
}) {
  const id = useId()
  const describedBy =
    [help && `${id}-help`, problems.length > 0 && `${id}-problems`].filter(Boolean).join(' ') ||
    undefined
  return (
    <div>
      <label htmlFor={id} className="mb-1 block text-sm font-medium">
        {label}
      </label>
      {cloneElement(children, {
        id,
        'aria-describedby': describedBy,
        ...(problems.length > 0 ? { 'aria-invalid': true } : {}),
      })}
      {help ? (
        <p id={`${id}-help`} className="mt-1 text-xs text-[var(--db-text-muted)]">
          {help}
        </p>
      ) : null}
      <Problems id={`${id}-problems`} list={problems} />
    </div>
  )
}

/** A name above several controls. */
export function Group({
  label,
  help,
  problems = [],
  children,
}: {
  label: string
  help?: string
  problems?: readonly PageProblem[]
  children: ReactNode
}) {
  const id = useId()
  return (
    <fieldset
      data-focus-scope
      aria-describedby={problems.length > 0 ? id : undefined}
      className="min-w-0 space-y-2"
    >
      <legend className="mb-1 text-sm font-medium">{label}</legend>
      {help ? <p className="text-xs text-[var(--db-text-muted)]">{help}</p> : null}
      {children}
      <Problems id={id} list={problems} />
    </fieldset>
  )
}

/** A checkbox with its label beside it. */
export function Check({
  label,
  help,
  problems = [],
  checked,
  onChange,
}: {
  label: string
  help?: string
  problems?: readonly PageProblem[]
  checked: boolean
  onChange: (checked: boolean) => void
}) {
  const id = useId()
  return (
    <div>
      <label className="flex min-h-6 items-start gap-2 text-sm">
        <input
          type="checkbox"
          className="mt-0.5 size-4 shrink-0 accent-[var(--db-accent)]"
          checked={checked}
          aria-describedby={help ? id : undefined}
          onChange={(event) => onChange(event.target.checked)}
        />
        <span>{label}</span>
      </label>
      {help ? (
        <p id={id} className="ml-6 text-xs text-[var(--db-text-muted)]">
          {help}
        </p>
      ) : null}
      <Problems list={problems} />
    </div>
  )
}
