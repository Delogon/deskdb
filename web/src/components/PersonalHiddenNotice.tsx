import { EyeOff } from 'lucide-react'
import { fill, plural, useI18n } from '../lib/i18n'

/**
 * Says that fields with personal data are hidden from the signed-in member.
 * The server reports only a count, never the names.
 */
export function PersonalHiddenNotice({ count }: { count: number | undefined }) {
  const { t, locale } = useI18n()
  if (!count) return null
  const text = plural(locale, count, {
    one: t.personalHiddenOne,
    other: fill(t.personalHiddenMany, { count }),
  })
  return (
    <p
      role="status"
      className="inline-flex items-center gap-1.5 rounded-md bg-[var(--db-surface-muted)] px-2 py-1 text-xs text-[var(--db-text-muted)]"
    >
      <EyeOff aria-hidden="true" className="h-3.5 w-3.5" />
      {text}
    </p>
  )
}
