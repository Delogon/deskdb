import { useState } from 'react'
import type { GridColumn, SelectEditorLabels, SelectOption } from '../types.ts'

export const defaultSelectLabels: SelectEditorLabels = {
  select: (column) => `Select ${column}`,
  filter: (column) => `Filter ${column}`,
  find: 'Find an option…',
  findOrCreate: 'Find or create option…',
  clear: 'Clear',
  empty: 'No options',
  done: 'Done',
  create: (name) => `Create “${name}”`,
  createFailed: 'The option could not be created.',
}

/** The longest option name a quick create accepts, in characters. */
const MAX_OPTION_NAME = 100

/** The search box of a select editor: the filtered options and whether the query can create one. */
export function useOptionSearch(
  options: readonly SelectOption[],
  initialInput: string | undefined,
  canCreateOptions: boolean,
) {
  const [query, setQuery] = useState(() => initialInput ?? '')
  const trimmed = query.trim()
  const lowered = trimmed.toLowerCase()
  const filtered = lowered
    ? options.filter((opt) => opt.name.toLowerCase().includes(lowered))
    : options
  const exactMatch = filtered.find((opt) => opt.name.toLowerCase() === lowered)
  const canCreate = Boolean(
    canCreateOptions &&
      trimmed !== '' &&
      Array.from(trimmed).length <= MAX_OPTION_NAME &&
      !exactMatch,
  )
  return { query, setQuery, trimmed, filtered, exactMatch, canCreate }
}

/** The quick-create flow of a select editor: ask the host for a new option named by the query. */
export function useQuickCreate({
  column,
  name,
  create,
  closed,
  onCreated,
}: {
  column: GridColumn
  name: string
  create?: (columnId: string, name: string) => Promise<SelectOption | null>
  /** True once the editor is gone: a late answer is dropped. */
  closed: { readonly current: boolean }
  onCreated: (option: SelectOption) => void
}) {
  const [creating, setCreating] = useState(false)
  const [createError, setCreateError] = useState(false)

  const run = async () => {
    if (!create || !name || creating) return
    setCreating(true)
    setCreateError(false)
    try {
      const created = await create(column.id, name)
      if (closed.current) return
      if (created) onCreated(created)
      else setCreateError(true)
    } catch {
      setCreateError(true)
    } finally {
      setCreating(false)
    }
  }

  return { creating, createError, setCreateError, run }
}
