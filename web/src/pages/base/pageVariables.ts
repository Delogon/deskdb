// The variables of one view of a page. Their values live in the address as
// `v.<name>`, so that a page with a filter set can be linked and the back
// button undoes it. Absent, a variable has its default; `null`, it is unset.
import type { PageVariable } from '../../lib/api/pages'

export type PageSearch = Record<string, unknown>

const prefix = 'v.'

/** The part of a page's address that belongs to it. */
export function validatePageSearch(search: Record<string, unknown>): PageSearch {
  return Object.fromEntries(
    Object.entries(search).filter(
      // edit=1 opens the editor.
      ([key, value]) =>
        (key === 'edit' && value === 1) || /^v\.[A-Za-z][A-Za-z0-9_]{0,31}$/.test(key),
    ),
  )
}

const isDate = (value: unknown): value is string =>
  typeof value === 'string' && /^\d{4}-\d{2}-\d{2}$/.test(value)

/** An address is typed by anybody: a value of the wrong type counts as unset. */
export function coerceVariable(type: PageVariable['type'], value: unknown): unknown {
  if (value === null || value === undefined || value === '') return undefined
  const text = (item: unknown) =>
    typeof item === 'string' || typeof item === 'number' || typeof item === 'boolean'
      ? String(item)
      : undefined
  switch (type) {
    case 'number': {
      const number = typeof value === 'string' && value.trim() ? Number(value) : value
      return typeof number === 'number' && Number.isFinite(number) ? number : undefined
    }
    case 'checkbox':
      return typeof value === 'boolean' ? value : undefined
    case 'date':
      return isDate(value) ? value : undefined
    case 'dateRange': {
      if (typeof value !== 'object' || Array.isArray(value)) return undefined
      const { from, to } = value as { from?: unknown; to?: unknown }
      if (!isDate(from) && !isDate(to)) return undefined
      return { ...(isDate(from) && { from }), ...(isDate(to) && { to }) }
    }
    case 'select':
      if (Array.isArray(value)) {
        const items = value.flatMap((item) => text(item) ?? [])
        return items.length ? items : undefined
      }
      return text(value)
    default:
      return text(value)
  }
}

/** The values of the declared variables: what is set, by name. */
export function readVariables(
  declared: readonly PageVariable[],
  search: PageSearch,
): Record<string, unknown> {
  const values: Record<string, unknown> = {}
  for (const variable of declared) {
    const key = prefix + variable.name
    const value = coerceVariable(variable.type, key in search ? search[key] : variable.default)
    if (value !== undefined) values[variable.name] = value
  }
  return values
}

/** A value of a variable as a key: what a person has picked in a visit. */
export const pickKey = (scope: string, name: string, value: unknown) =>
  JSON.stringify([scope, name, value ?? null])

/**
 * The variables that the address sets and the person did not: anybody can
 * write an address, so a button asks before it uses one of these.
 */
export function unpickedVariables(
  scope: string,
  search: PageSearch,
  values: Record<string, unknown>,
  picked: ReadonlySet<string>,
): string[] {
  return Object.keys(values).filter(
    (name) => prefix + name in search && !picked.has(pickKey(scope, name, values[name])),
  )
}

/** The address after a variable was set, or unset with undefined. */
export function writeVariable(
  declared: readonly PageVariable[],
  search: PageSearch,
  name: string,
  value: unknown,
): PageSearch {
  const variable = declared.find((candidate) => candidate.name === name)
  if (!variable) return search
  const next = { ...search }
  const key = prefix + name
  const coerced = coerceVariable(variable.type, value)
  const fallback = coerceVariable(variable.type, variable.default)
  if (JSON.stringify(coerced) === JSON.stringify(fallback)) delete next[key]
  else next[key] = coerced === undefined ? null : coerced
  return next
}

/** The values with "me" in a person variable replaced by the viewer's id. */
export function resolvePeople(
  declared: readonly PageVariable[],
  values: Record<string, unknown>,
  userId: string | undefined,
): Record<string, unknown> {
  const out = { ...values }
  for (const { name, type } of declared) {
    if (type === 'person' && out[name] === 'me') out[name] = userId
  }
  return out
}

/** me, today and now, as the server fills them for filters. */
export function builtinVariables(
  userId: string | undefined,
  timeZone: string | undefined,
  now = new Date(),
): Record<string, unknown> {
  const format = (zone: string) =>
    new Intl.DateTimeFormat('en-CA', {
      timeZone: zone,
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
    }).format(now)
  let today: string
  try {
    today = format(timeZone || 'UTC')
  } catch {
    today = format('UTC')
  }
  return { me: userId, today, now: now.toISOString() }
}
