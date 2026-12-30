// A link field in the record drawer: the linked records as chips, each of
// which can be unlinked, and the record picker to link more. Every change is
// shown and saved at once, through the same record write the grid uses.
// Changes made while a save runs go out together when it ends.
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

type Wanted = ReadonlyMap<string, boolean>
const nothing: Wanted = new Map()

/** The stored list with the wanted links added and unwanted ones taken out. */
function apply(stored: readonly string[], wanted: Wanted): string[] {
  return [
    ...stored.filter((id) => wanted.get(id) !== false),
    ...[...wanted].flatMap(([id, on]) => (on && !stored.includes(id) ? [id] : [])),
  ]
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
  // What the person has chosen and the server has not yet confirmed: whether
  // each touched record is to be linked. It is applied to the stored list, so
  // that a link made elsewhere in the meantime is kept.
  const [wanted, setWanted] = useState<Wanted>(nothing)
  const wantedRef = useRef(wanted)
  const stored = getLinkIds(value)
  const storedRef = useRef(stored)
  storedRef.current = stored
  const saveRef = useRef(onSave)
  saveRef.current = onSave
  const ids = apply(stored, wanted)
  const row = useMemo(() => ({ id: recordId, values: {} }), [recordId])
  const [known, setKnown] = useState<Readonly<Record<string, string>>>({})
  const [open, setOpen] = useState(false)
  const [creating, setCreating] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const busy = useRef(false)
  const areaRef = useRef<HTMLFieldSetElement>(null)
  const labelId = `${id}-label`

  useOutsideDismiss(areaRef, () => setOpen(false))

  const labelOf = (recordId: string) =>
    known[recordId] ?? field.linkLabels?.[recordId] ?? shortLinkId(recordId)

  const want = (changes: Wanted) => {
    wantedRef.current = changes
    setWanted(changes)
  }

  // One save at a time, each with everything chosen so far.
  const saveWanted = async () => {
    if (busy.current) return
    busy.current = true
    try {
      let sent: Wanted
      do {
        sent = wantedRef.current
        const next = apply(storedRef.current, sent)
        await saveRef.current(next.length > 0 ? next : null)
      } while (wantedRef.current !== sent)
    } catch (err) {
      // The stored list shows again: nothing chosen since is kept.
      setError(describeError(err))
    } finally {
      busy.current = false
      want(nothing)
    }
  }

  const setLinked = (linked: string, on: boolean) => {
    setError(null)
    want(new Map(wantedRef.current).set(linked, on))
    void saveWanted()
  }

  // From the newest choice, not the last render: two clicks in a row toggle twice.
  const toggle = ({ id: linked }: LinkRecord) =>
    setLinked(linked, !apply(storedRef.current, wantedRef.current).includes(linked))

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
            onUnlink={(linked) => setLinked(linked, false)}
            disabled={creating}
          />
        ) : (
          <p className="text-xs text-[var(--db-text-muted)]">{labels.none}</p>
        )}
        <button
          type="button"
          aria-expanded={open}
          aria-controls={open ? pickerId : undefined}
          disabled={creating}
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
                disabled={creating}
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
