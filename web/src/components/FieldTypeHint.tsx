// M8-P18: what the field's header menu says about a text field that could have
// another type. Loaded on demand, for people who may change the schema.
import { useQuery } from '@tanstack/react-query'
import { useRouter } from '@tanstack/react-router'
import { Lightbulb } from 'lucide-react'
import { unwrap } from '../lib/api/errors'
import { getTableHealth } from '../lib/api/generated'
import { tableOptions } from '../lib/api/queries'
import { healthKeys } from '../lib/api/tableHealth'
import { fill, useI18n } from '../lib/i18n'
import { useSuggestionText } from '../locales/suggestions'
import type { FieldConversionSpec } from './FieldConversion'
import { fieldTypeLabel } from './field-modal/fieldTypeCatalog'

export default function FieldTypeHint({
  tableId,
  fieldId,
  onReview,
}: {
  tableId: string
  fieldId: string
  onReview: (spec: FieldConversionSpec) => void
}) {
  const { t } = useI18n()
  const s = useSuggestionText()
  const router = useRouter({ warn: false })
  const baseId = useQuery(tableOptions(tableId)).data?.baseId ?? ''
  const health = useQuery({
    queryKey: [...healthKeys.base(baseId), tableId],
    enabled: baseId !== '',
    queryFn: async () => unwrap(getTableHealth({ path: { baseId, tableId } })),
    staleTime: 30_000,
  })
  const finding = health.data?.findings?.find(
    (f) => f.kind === 'field.type_candidate' && !f.dismissed && f.fields?.[0]?.id === fieldId,
  )
  if (!finding) return null
  const { type, options, values } = finding.evidence as {
    type: string
    options: Record<string, unknown>
    values?: number
  }
  return (
    <div className="border-t border-[var(--db-border-subtle)] pt-1">
      <button
        type="button"
        role="menuitem"
        onClick={() => onReview({ type, options })}
        className="flex w-full items-center gap-2.5 px-3 py-1.5 text-left text-sm text-[var(--db-accent)] hover:bg-[var(--db-surface-hover)] focus:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-[var(--db-accent)]"
      >
        <Lightbulb aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
        <span>
          {fill(values ? s.fieldTypeHintValues : s.fieldTypeHint, {
            type: fieldTypeLabel(type, t),
            count: values ?? 0,
          })}
        </span>
      </button>
      <a
        role="menuitem"
        href={`/bases/${baseId}?tab=suggestions`}
        onClick={(e) => {
          if (!router || e.metaKey || e.ctrlKey || e.shiftKey) return
          e.preventDefault()
          void router.navigate({
            to: '/bases/$baseId',
            params: { baseId },
            search: { tab: 'suggestions' },
          })
        }}
        className="block py-1.5 pr-3 pl-9 text-xs text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] focus:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-[var(--db-accent)]"
      >
        {s.allSuggestions}
      </a>
    </div>
  )
}
