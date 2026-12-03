// A link field in the record drawer: the linked records as chips, each of
// which can be unlinked, and the record picker to link more. Every change is
// saved at once, through the same record write the grid uses.
import {
  getLinkIds,
  LinkChips,
  type LinkEditorLabels,
  LinkPicker,
  type LinkRecord,
  type LinkRecordPage,
  shortLinkId,
  useOutsideDismiss,
} from '@deskdb/grid'
import { useId, useMemo, useRef, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'

export type SearchLinkRecords = (columnId: string, query: string) => Promise<LinkRecordPage>
export type CreateLinkRecord = (columnId: string, text: string) => Promise<LinkRecord | null>

interface LinkFieldProps {
  field: {
    id: string
    name: string
    link?: { selfLink?: boolean }
    linkLabels?: Readonly<Record<string, string>>
  }
  /** The record that holds the link. */
  recordId: string
  value: unknown
  labels: LinkEditorLabels
  searchLinkRecords: SearchLinkRecords
  createLinkRecord?: CreateLinkRecord
  /** Saves the whole list; null clears the field. */
  onSave: (value: string[] | null) => Promise<void>
}

export function LinkField({
  field,
  recordId,
  value,
  labels,
  searchLinkRecords,
  createLinkRecord,
  onSave,
}: LinkFieldProps) {
  const id = useId()
  const pickerId = `${id}-picker`
  const ids = getLinkIds(value)
  const row = useMemo(() => ({ id: recordId, values: {} }), [recordId])
  const [known, setKnown] = useState<Readonly<Record<string, string>>>({})
  const [open, setOpen] = useState(false)
  const [pending, setPending] = useState(false)
  const [creating, setCreating] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const busy = useRef(false)
  const areaRef = useRef<HTMLFieldSetElement>(null)
  const labelId = `${id}-label`

  useOutsideDismiss(areaRef, () => setOpen(false))

  const labelOf = (recordId: string) =>
    known[recordId] ?? field.linkLabels?.[recordId] ?? shortLinkId(recordId)

  const save = async (next: string[]) => {
    if (busy.current) return
    busy.current = true
    setPending(true)
    setError(null)
    try {
      await onSave(next.length > 0 ? next : null)
    } catch (err) {
      setError(describeError(err))
    } finally {
      busy.current = false
      setPending(false)
    }
  }

  const toggle = ({ id: linked }: LinkRecord) =>
    save(ids.includes(linked) ? ids.filter((item) => item !== linked) : [...ids, linked])

  const disabled = pending || creating

  return (
    <div className="space-y-1.5">
      <p id={labelId} className="text-sm font-medium">
        {field.name}
      </p>
      <fieldset
        ref={areaRef}
        aria-labelledby={labelId}
        className="space-y-2 rounded-lg border border-[var(--db-border)] p-2.5"
      >
        {ids.length > 0 ? (
          <LinkChips
            selected={ids}
            labelOf={labelOf}
            labels={labels}
            selfId={field.link?.selfLink ? recordId : undefined}
            onUnlink={(linked) => void save(ids.filter((item) => item !== linked))}
            disabled={disabled}
          />
        ) : (
          <p className="text-xs text-[var(--db-text-muted)]">{labels.none}</p>
        )}
        <button
          type="button"
          aria-expanded={open}
          aria-controls={open ? pickerId : undefined}
          disabled={disabled}
          onClick={() => {
            setOpen((current) => !current)
            setError(null)
          }}
          className="inline-flex items-center gap-1 rounded-md border border-[var(--db-border)] px-2.5 py-1.5 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40"
        >
          <span aria-hidden="true">+</span>
          {labels.add}
        </button>
        {open ? (
          <div
            id={pickerId}
            className="space-y-2 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] p-2"
          >
            <LinkPicker
              column={{ id: field.id, name: field.name, type: 'link' }}
              row={row}
              selected={ids}
              onToggle={toggle}
              labels={labels}
              searchLinkRecords={searchLinkRecords}
              createLinkRecord={createLinkRecord}
              disabled={pending}
              onEscape={() => setOpen(false)}
              onSeen={(record) =>
                setKnown((previous) =>
                  previous[record.id] === record.label
                    ? previous
                    : { ...previous, [record.id]: record.label },
                )
              }
              onBusyChange={setCreating}
            />
            <div className="flex justify-end">
              <button
                type="button"
                disabled={disabled}
                onClick={() => setOpen(false)}
                className="rounded bg-[var(--db-accent)] px-2.5 py-1 text-xs font-medium text-[var(--db-accent-text)] hover:bg-[var(--db-accent-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-60"
              >
                {labels.done}
              </button>
            </div>
          </div>
        ) : null}
      </fieldset>
      {error ? (
        <p role="alert" className="text-xs text-[var(--db-danger)]">
          {error}
        </p>
      ) : null}
    </div>
  )
}
