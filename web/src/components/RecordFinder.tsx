// A search box that lists the records of a table by their primary value and
// hands back the one that is chosen (M7-D11: "show in tree", the start of a
// network, the new parent of a record). It is a combobox: the list follows
// the arrow keys and Enter, and the input keeps the focus.
import { useQuery } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { unwrap } from '../lib/api/errors'
import { type Filter, queryRecords } from '../lib/api/generated'
import { fill, useI18n } from '../lib/i18n'
import { useDebouncedValue } from '../lib/useDebouncedValue'

export interface FoundRecord {
  id: string
  label: string
}

interface Props {
  tableId: string
  /** The field the records are named and searched by. */
  primaryId: string | undefined
  label: string
  filter?: Filter
  /** Records that cannot be chosen. */
  exclude?: ReadonlySet<string>
  onPick: (record: FoundRecord) => void
}

export function RecordFinder({ tableId, primaryId, label, filter, exclude, onPick }: Props) {
  const { t } = useI18n()
  const [text, setText] = useState('')
  const [active, setActive] = useState(0)
  const term = useDebouncedValue(text.trim(), 250)
  const listId = useId()
  const optionId = (index: number) => `${listId}-${index}`
  const found = useQuery({
    queryKey: ['record-finder', tableId, primaryId, term, filter],
    queryFn: async () => {
      const page = await unwrap(
        queryRecords({
          path: { tableId },
          body: {
            limit: 10,
            search: term || undefined,
            searchFieldIds: term && primaryId ? [primaryId] : undefined,
            fieldIds: primaryId ? [primaryId] : [],
            filter,
          },
        }),
      )
      return (page.records ?? []).map((record) => {
        const value = primaryId ? record.values?.[primaryId] : undefined
        return {
          id: record.id,
          label: value == null || value === '' ? t.viewUntitled : String(value),
        }
      })
    },
    enabled: Boolean(primaryId) && term.length > 0,
  })
  const options = (found.data ?? []).filter((record) => !exclude?.has(record.id))
  const open = term.length > 0 && text.trim() === term

  const pick = (record: FoundRecord) => {
    setText('')
    setActive(0)
    onPick(record)
  }

  return (
    <div className="relative">
      <input
        type="search"
        role="combobox"
        aria-label={label}
        aria-expanded={open && options.length > 0}
        aria-controls={listId}
        aria-autocomplete="list"
        aria-activedescendant={open && options.length > 0 ? optionId(active) : undefined}
        value={text}
        placeholder={label}
        onChange={(event) => {
          setText(event.target.value)
          setActive(0)
        }}
        onKeyDown={(event) => {
          if (event.key === 'ArrowDown' && options.length) {
            event.preventDefault()
            setActive((active + 1) % options.length)
          } else if (event.key === 'ArrowUp' && options.length) {
            event.preventDefault()
            setActive((active - 1 + options.length) % options.length)
          } else if (event.key === 'Enter' && open && options[active]) {
            event.preventDefault()
            pick(options[active])
          } else if (event.key === 'Escape' && text) {
            event.preventDefault()
            event.stopPropagation()
            setText('')
          }
        }}
        className="min-h-8 w-56 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2 text-xs focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
      />
      {/* The ARIA combobox pattern: the input keeps the focus and names the active option. */}
      <ul
        id={listId}
        // biome-ignore lint/a11y/noNoninteractiveElementToInteractiveRole: the list of a combobox
        role="listbox"
        aria-label={label}
        hidden={!open || options.length === 0}
        className="absolute z-20 mt-1 max-h-64 w-72 overflow-auto rounded-md border border-[var(--db-border)] bg-[var(--db-surface-elevated)] p-1 text-xs shadow-lg"
      >
        {options.map((record, index) => (
          <li
            key={record.id}
            id={optionId(index)}
            // biome-ignore lint/a11y/noNoninteractiveElementToInteractiveRole: an option of a combobox
            role="option"
            tabIndex={-1}
            aria-selected={index === active}
            onMouseDown={(event) => {
              event.preventDefault()
              pick(record)
            }}
            className={`cursor-pointer rounded px-2 py-1.5 ${index === active ? 'bg-[var(--db-accent-soft)]' : ''}`}
          >
            {record.label}
          </li>
        ))}
      </ul>
      <p className="sr-only" aria-live="polite">
        {open && !found.isFetching
          ? options.length
            ? fill(t.finderResults, { count: options.length })
            : t.finderNone
          : ''}
      </p>
    </div>
  )
}
