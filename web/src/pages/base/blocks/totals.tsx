// Weighted sums over the lines of one record: one row for each number field of
// the linked items, in groups that fold.
import { ChevronRight } from 'lucide-react'
import { useEffect, useId, useRef, useState } from 'react'
import { Button, focusRing, TextInput } from '../../../components/ui'
import { fill, formatNumber, plural, useI18n } from '../../../lib/i18n'
import { usePageText } from '../../../locales/pages'
import { useBlockPage } from './context'
import { approximate, type Exact, formatAmount, type NumberOptions } from './totalsFormat'
import type { BlockComponentProps } from './types'

export const hasData = true
/** Opened groups make the block taller instead of scrolling inside it. */
export const grows = true

/** One row. The server leaves out what the viewer may not see. */
export interface TotalsRow {
  fieldId: string
  name: string
  options?: NumberOptions
  unit?: string
  /** null: no line has a value. */
  total: Exact | null
  perUnit?: Exact
  reference?: Exact
  percent?: Exact
  missing: number
}

export interface TotalsResult {
  recordId?: string
  lines: number
  skipped: number
  divideBy?: { name: string; options?: NumberOptions; value: Exact | null }
  groups: { name?: string; fields: TotalsRow[] }[]
}

/** From this many rows on there is a search, and two columns on a wide block. */
const MANY_ROWS = 15
const SPLIT_ROWS = 10
/** The widths in pixels from which two tables fit next to each other, and one with all columns. */
const WIDE = 860
const NORMAL = 440

type Room = 'narrow' | 'normal' | 'wide'

function isHidden(row: TotalsRow, hide: string | undefined) {
  if (hide !== 'empty' && hide !== 'zero') return false
  // A total of 0 with unknown values may be anything.
  return row.total === null || (hide === 'zero' && row.total === 0 && row.missing === 0)
}

function useRoom() {
  const ref = useRef<HTMLDivElement>(null)
  const [room, setRoom] = useState<Room>('normal')
  useEffect(() => {
    const element = ref.current
    if (!element || typeof ResizeObserver !== 'function') return
    const measure = () => {
      const width = element.clientWidth
      setRoom(width >= WIDE ? 'wide' : width >= NORMAL ? 'normal' : 'narrow')
    }
    const observer = new ResizeObserver(measure)
    observer.observe(element)
    measure()
    return () => observer.disconnect()
  }, [])
  return [ref, room] as const
}

export default function TotalsBlock({ props, result }: BlockComponentProps<'totals'>) {
  const text = usePageText()
  const { locale } = useI18n()
  const { headingOffset } = useBlockPage()
  const [ref, room] = useRoom()
  const [search, setSearch] = useState('')
  const [showAll, setShowAll] = useState(false)
  const [folded, setFolded] = useState<Record<number, boolean>>({})

  const data = result as unknown as Partial<TotalsResult> | undefined
  const groups = data?.groups ?? []
  const lines = data?.lines ?? 0
  const skipped = data?.skipped ?? 0
  const divideBy = data?.divideBy
  const rows = groups.flatMap((group) => group.fields)
  const hidden = rows.filter((row) => isHidden(row, props.hide)).length
  const word = search.trim().toLocaleLowerCase(locale)
  const searchable = rows.length >= MANY_ROWS
  const count = (value: number) => formatNumber(locale, value)

  // The first group with something to show is open, the others are folded.
  const shown = groups
    .map((group, index) => ({
      name: group.name,
      index,
      fields: group.fields.filter((row) =>
        word
          ? row.name.toLocaleLowerCase(locale).includes(word)
          : showAll || !isHidden(row, props.hide),
      ),
    }))
    .filter((group) => group.fields.length > 0)
  const found = shown.reduce((sum, group) => sum + group.fields.length, 0)

  const Label = `h${3 - headingOffset}` as 'h2' | 'h3'
  const columns: Columns = {
    perUnit: divideBy?.value != null && rows.some((row) => row.perUnit != null),
    perUnitLabel: props.unitLabel || text.totalsPerUnit,
    counted: lines - skipped,
  }

  let body = (
    <>
      {searchable ? (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <TextInput
            type="search"
            value={search}
            aria-label={text.totalsSearch}
            placeholder={text.totalsSearch}
            onChange={(event) => setSearch(event.target.value)}
            className="max-w-64"
          />
          <p role="status" className="text-xs text-[var(--db-text-muted)]">
            {word
              ? found === 0
                ? text.totalsNoMatch
                : fill(plural(locale, found, text.totalsFound), { count: count(found) })
              : null}
          </p>
        </div>
      ) : null}
      {shown.map((group, position) => (
        <Group
          key={group.index}
          name={group.name ?? (groups.length > 1 ? text.totalsOther : undefined)}
          label={props.label}
          rows={group.fields}
          columns={columns}
          room={room}
          open={Boolean(word) || !(folded[group.index] ?? position > 0)}
          onToggle={
            word
              ? undefined
              : () =>
                  setFolded((old) => ({
                    ...old,
                    [group.index]: !(old[group.index] ?? position > 0),
                  }))
          }
        />
      ))}
      {hidden > 0 && !word ? (
        <Button
          variant="quiet"
          className="self-start"
          aria-expanded={showAll}
          onClick={() => setShowAll(!showAll)}
        >
          {showAll
            ? text.totalsHideEmpty
            : fill(plural(locale, hidden, text.totalsShowEmpty), { count: count(hidden) })}
        </Button>
      ) : null}
    </>
  )
  if (!data?.recordId) body = <Empty>{text.totalsNoRecord}</Empty>
  else if (lines === 0) body = <Empty>{text.totalsNoLines}</Empty>
  else if (rows.length === 0) body = <Empty>{text.totalsNoFields}</Empty>

  const notes = data?.recordId
    ? [
        divideBy
          ? divideBy.value != null && approximate(divideBy.value) > 0
            ? fill(text.totalsDivided, {
                name: divideBy.name,
                value: formatAmount(locale, divideBy.value, divideBy.options),
              })
            : fill(text.totalsNoDivisor, { name: divideBy.name })
          : null,
        skipped > 0
          ? fill(plural(locale, skipped, text.totalsSkipped), {
              count: count(skipped),
              lines: count(lines),
            })
          : null,
      ].filter((note) => note !== null)
    : []

  return (
    // The card of a block that grows: at least its h rows, as wide as the block.
    <div className="min-h-[var(--height)] min-w-0 flex-1 overflow-x-auto rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] p-3">
      <div ref={ref} className="flex flex-col gap-3 text-sm">
        {props.label ? <Label className="font-semibold">{props.label}</Label> : null}
        {notes.length > 0 ? (
          <div className="text-xs text-[var(--db-text-muted)]">
            {notes.map((note) => (
              <p key={note}>{note}</p>
            ))}
          </div>
        ) : null}
        {body}
      </div>
    </div>
  )
}

function Empty({ children }: { children: string }) {
  return <p className="text-[var(--db-text-muted)]">{children}</p>
}

interface Columns {
  perUnit: boolean
  perUnitLabel: string
  /** The lines that count. */
  counted: number
}

function Group({
  name,
  label,
  rows,
  columns,
  room,
  open,
  onToggle,
}: {
  name: string | undefined
  label: string | undefined
  rows: TotalsRow[]
  columns: Columns
  room: Room
  open: boolean
  /** Absent while a search keeps every group open. */
  onToggle: (() => void) | undefined
}) {
  const text = usePageText()
  const { locale } = useI18n()
  const { headingOffset } = useBlockPage()
  const id = useId()
  const Heading = `h${4 - headingOffset}` as 'h3' | 'h4'
  const caption = name ?? label ?? text.pageBlockTotals
  const middle =
    room === 'wide' && rows.length >= SPLIT_ROWS ? Math.ceil(rows.length / 2) : rows.length
  const parts = [rows.slice(0, middle), rows.slice(middle)].filter((part) => part.length > 0)

  const tables = parts.map((part, index) => (
    <Table
      key={part[0]?.fieldId}
      caption={
        parts.length > 1 ? fill(text.totalsPart, { name: caption, part: index + 1 }) : caption
      }
      rows={part}
      columns={columns}
      narrow={room === 'narrow'}
    />
  ))
  const content = (
    <div className={parts.length > 1 ? 'grid grid-cols-2 items-start gap-x-8' : undefined}>
      {tables}
    </div>
  )
  if (!name) return content
  return (
    <div>
      <Heading className="border-b border-[var(--db-border)] font-semibold">
        {onToggle ? (
          <button
            type="button"
            aria-expanded={open}
            aria-controls={open ? id : undefined}
            onClick={onToggle}
            className={`flex w-full items-center gap-1.5 rounded py-1.5 text-left hover:bg-[var(--db-surface-hover)] ${focusRing}`}
          >
            <ChevronRight
              aria-hidden="true"
              className={`h-4 w-4 shrink-0 text-[var(--db-text-muted)] ${open ? 'rotate-90' : ''}`}
            />
            <span className="min-w-0 break-words">{name}</span>
            <span className="font-normal text-[var(--db-text-muted)]">
              {formatNumber(locale, rows.length)}
            </span>
          </button>
        ) : (
          <span className="block py-1.5">{name}</span>
        )}
      </Heading>
      {open ? <div id={id}>{content}</div> : null}
    </div>
  )
}

const number = 'py-1 pl-3 text-right align-top tabular-nums'

function Table({
  caption,
  rows,
  columns,
  narrow,
}: {
  caption: string
  rows: TotalsRow[]
  columns: Columns
  /** Too narrow for a column of its own: the share stands below the amount. */
  narrow: boolean
}) {
  const text = usePageText()
  const { locale } = useI18n()
  const hasPercent = !narrow && rows.some((row) => row.percent != null)
  const below = (row: TotalsRow) =>
    narrow && row.percent != null ? <Percent row={row} percent={row.percent} small /> : null
  return (
    <table className="w-full border-collapse">
      <caption className="sr-only">{caption}</caption>
      <thead>
        <tr className="border-b border-[var(--db-border)] text-xs text-[var(--db-text-muted)]">
          <th scope="col" className="py-1 text-left font-medium">
            {text.totalsField}
          </th>
          <th scope="col" className="py-1 pl-3 text-right font-medium">
            {text.totalsTotal}
          </th>
          {columns.perUnit ? (
            <th scope="col" className="py-1 pl-3 text-right font-medium">
              {columns.perUnitLabel}
            </th>
          ) : null}
          {hasPercent ? (
            <th scope="col" className="py-1 pl-3 text-right font-medium">
              {text.totalsReference}
            </th>
          ) : null}
        </tr>
      </thead>
      <tbody>
        {rows.map((row) => (
          <tr
            key={row.fieldId}
            className="border-b border-[var(--db-border)] last:border-b-0 hover:bg-[var(--db-surface-hover)]"
          >
            <th scope="row" className="py-1 text-left align-top font-normal">
              <span className="break-words">{row.name}</span>
              {row.missing > 0 && row.total !== null ? (
                <span className="block text-xs text-[var(--db-text-muted)]">
                  {fill(plural(locale, row.missing, text.totalsMissing), {
                    count: formatNumber(locale, row.missing),
                    lines: formatNumber(locale, columns.counted),
                  })}
                </span>
              ) : null}
            </th>
            <td className={number}>
              {row.total === null ? (
                <span className="text-[var(--db-text-muted)]">{text.totalsNoValue}</span>
              ) : (
                <Amount value={row.total} row={row} />
              )}
              {columns.perUnit ? null : below(row)}
            </td>
            {columns.perUnit ? (
              <td className={number}>
                {row.perUnit != null ? <Amount value={row.perUnit} row={row} /> : null}
                {below(row)}
              </td>
            ) : null}
            {hasPercent ? (
              <td className={`${number} w-32`}>
                {row.percent != null ? <Percent row={row} percent={row.percent} /> : null}
              </td>
            ) : null}
          </tr>
        ))}
      </tbody>
    </table>
  )
}

function Amount({ value, row }: { value: Exact; row: TotalsRow }) {
  const { locale } = useI18n()
  return (
    <span className="whitespace-nowrap">{formatAmount(locale, value, row.options, row.unit)}</span>
  )
}

/** The share of the reference: said in words, and drawn as a bar up to 100 percent. */
function Percent({
  row,
  percent,
  small = false,
}: {
  row: TotalsRow
  percent: Exact
  small?: boolean
}) {
  const text = usePageText()
  const { locale } = useI18n()
  const hundredths = approximate(percent)
  const share = formatNumber(locale, hundredths / 100, {
    style: 'percent',
    maximumFractionDigits: 1,
  })
  const amount = formatAmount(locale, row.reference ?? 0, row.options, row.unit, true)
  return (
    <>
      <span className={`flex items-center justify-end gap-2 ${small ? 'text-xs' : ''}`}>
        <span
          aria-hidden="true"
          className="block h-1.5 w-12 shrink-0 overflow-hidden rounded-full bg-[var(--db-border)]"
        >
          <span
            className="block h-full bg-[var(--db-accent)]"
            style={{ width: `${Math.min(100, Math.max(0, hundredths))}%` }}
          />
        </span>
        <span className="min-w-10 whitespace-nowrap">{share}</span>
      </span>{' '}
      <span className="block whitespace-nowrap text-xs text-[var(--db-text-muted)]">
        {fill(text.totalsOf, { amount })}
      </span>
    </>
  )
}
