// M8-P20: the number of open suggestions in the header of a base, for a person
// who can act on at least one. Loaded on demand; it never pops up.
import { Link } from '@tanstack/react-router'
import { Lightbulb } from 'lucide-react'
import { useSuggestionCount } from '../lib/api/suggestions'
import { fill } from '../lib/i18n'
import { useSuggestionText } from '../locales/suggestions'

export default function SuggestionsBadge({ baseId }: { baseId: string }) {
  const s = useSuggestionText()
  const count = useSuggestionCount(baseId).data?.count ?? 0
  if (count === 0) return null
  const label = fill(count === 1 ? s.badgeOne : s.badge, { count })
  return (
    <Link
      to="/bases/$baseId"
      params={{ baseId }}
      search={{ tab: 'suggestions' }}
      aria-label={label}
      title={label}
      className="inline-flex min-h-7 shrink-0 items-center gap-1 rounded-full border border-[var(--db-border)] bg-[var(--db-surface)] px-2 text-xs font-medium tabular-nums text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] max-md:min-h-11 max-md:px-3"
    >
      <Lightbulb aria-hidden="true" className="h-3.5 w-3.5 text-[var(--db-accent)]" />
      {count}
    </Link>
  )
}
