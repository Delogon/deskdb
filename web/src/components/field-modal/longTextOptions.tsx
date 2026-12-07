import type { OptionEditor, Options } from './types'

export interface LongTextDraft {
  richText: boolean
}

export const longTextOptions: OptionEditor<LongTextDraft> = {
  parse: (options?: Options) => ({ richText: Boolean(options?.richText) }),
  build: ({ richText }, ctx) => {
    if (richText) return { richText: true }
    // Turning rich text off has to be said, or the server keeps it.
    if (ctx.mode === 'edit' && ctx.initial?.richText) return { richText: false }
    return undefined
  },
  Editor: ({ draft, onChange, t }) => (
    <section className="rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3">
      <label className="flex cursor-pointer items-center gap-2 text-sm text-[var(--db-text)]">
        <input
          type="checkbox"
          checked={draft.richText}
          onChange={(e) => onChange({ richText: e.target.checked })}
          className="h-4 w-4 rounded accent-[var(--db-accent)]"
        />
        <span>{t.fieldRichTextToggle}</span>
      </label>
    </section>
  ),
}
