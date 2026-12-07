import type { ComponentType } from 'react'
import type { Messages } from '../../lib/i18n'

export type Options = Record<string, unknown>

/** What the editors of a field type read besides their own draft. */
export interface EditorEnv {
  mode: 'create' | 'edit'
  /** The type of field being set up. */
  type: string
  /** The field being edited, in edit mode. */
  fieldId?: string
  /** The table the field belongs to, which a link may point at too. */
  tableId?: string
  /** The server's last answer about the field, shown by editors that format it. */
  error?: string | null
  pending: boolean
  merging: boolean
  tables: readonly { id: string; name: string }[]
  linkFields: readonly { id: string; name: string; targetTableId: string }[]
  loadTargetFields?: (tableId: string) => Promise<readonly { id: string; name: string }[]>
  onMerge?: (sourceIds: string[], targetId: string) => Promise<void>
}

/** What the default-value input holds: one text, or several option ids. */
export interface DefaultDraft {
  input: string
  multi: string[]
}

/** What `parse` and `build` know of the field being edited. */
export interface DraftContext {
  mode: 'create' | 'edit'
  /** The options the field had when the dialog opened. */
  initial?: Options
  fields: readonly { id: string; name: string }[]
  tableId?: string
}

/**
 * How the dialog handles the options of one kind of field: read them into a
 * draft, edit the draft, check it, and write it back as the options the
 * server takes. Adding a kind of field is one module with this shape.
 */
export interface OptionEditor<Draft> {
  parse: (options: Options | undefined, ctx: DraftContext) => Draft
  /** The options to send, or nothing to send none. */
  build: (draft: Draft, ctx: DraftContext) => Options | undefined
  /** What is wrong with the draft, in the person's words. */
  validate?: (draft: Draft, t: Messages) => string | undefined
  /** The person chose this type of field: set the draft up for a fresh field of it. */
  onChoose?: (draft: Draft, env: EditorEnv) => Draft
  /** The default value fitted to the draft, when the draft changes what a default can be. */
  fitDefault?: (draft: Draft, value: DefaultDraft) => DefaultDraft
  /** The options the server last had, which an edit sends back so a stale edit is refused. */
  expected?: (draft: Draft) => Options | undefined
  Editor: ComponentType<{
    draft: Draft
    onChange: (draft: Draft) => void
    env: EditorEnv
    t: Messages
  }>
}

export const inputClassName =
  'w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]'

export const sectionClassName =
  'space-y-3 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3'

export const headingClassName =
  'text-xs font-semibold uppercase tracking-wider text-[var(--db-text-muted)]'
