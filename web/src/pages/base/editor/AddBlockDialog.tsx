// Adds a block: what kind, then the table it is about, and for a block about
// one record, how that record is chosen. The rest is filled in.
import { useQueryClient } from '@tanstack/react-query'
import {
  ChartColumn,
  FilePenLine,
  Filter,
  Hash,
  Heading,
  IdCard,
  Images,
  Kanban,
  LayoutGrid,
  Link2,
  List,
  type LucideIcon,
  Minus,
  MousePointerClick,
  Pilcrow,
  Sigma,
  SquareDashed,
} from 'lucide-react'
import { useEffect, useId, useRef, useState } from 'react'
import { Modal } from '../../../components/Modal'
import { Button, focusRing, TextInput } from '../../../components/ui'
import { describe as describeError } from '../../../lib/api/errors'
import type { Table } from '../../../lib/api/generated'
import type { PageVariable } from '../../../lib/api/pages'
import { tableOptions } from '../../../lib/api/queries'
import { fill, useI18n } from '../../../lib/i18n'
import { type PageMessages, usePageText } from '../../../locales/pages'
import type { BlockInfo } from './api'
import { useEditorKit } from './context'
import { needsRecord, needsTable, startProps } from './defaults'
import { NewVariable, TablePicker, useVariableName } from './pickers'
import { Row } from './Row'
import { SoftButton } from './SoftButton'
import type { PropSchema, Props } from './schema'
import { RecordValue } from './values'
import { filterTypes } from './variables'

const icons: Record<string, LucideIcon> = {
  heading: Heading,
  text: Pilcrow,
  divider: Minus,
  links: Link2,
  list: List,
  board: Kanban,
  gallery: Images,
  record: IdCard,
  view: LayoutGrid,
  form: FilePenLine,
  filter: Filter,
  button: MousePointerClick,
  metric: Hash,
  chart: ChartColumn,
  totals: Sigma,
}

/** The kinds in the order that people look for them; others follow. */
const order = Object.keys(icons)

export function blockName(text: PageMessages, type: string): string {
  return (text.editorBlocks as Record<string, { name: string }>)[type]?.name ?? type
}

const purposeOf = (text: PageMessages, info: BlockInfo): string =>
  (text.editorBlocks as Record<string, { purpose: string }>)[info.name]?.purpose ?? info.summary

export interface NewBlock {
  type: string
  props: Props
  /** A variable to declare with it. */
  variable?: PageVariable
  /** Whether a filter block that sets the variable comes with it. */
  withFilter?: boolean
}

type How = 'filter' | 'fixed' | 'later' | `use:${string}`

export function AddBlockDialog({
  open,
  catalogue,
  onClose,
  onAdd,
}: {
  open: boolean
  catalogue: readonly BlockInfo[]
  onClose: () => void
  onAdd: (block: NewBlock) => void
}) {
  const { t } = useI18n()
  const text = usePageText()
  const queryClient = useQueryClient()
  const { tables } = useEditorKit()
  const [search, setSearch] = useState('')
  const [chosen, setChosen] = useState<BlockInfo>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const body = useRef<HTMLDivElement>(null)
  const step = useRef<HTMLDivElement>(null)
  const previous = useRef<string>(undefined)

  // The button that was pressed goes with its step: the focus follows.
  useEffect(() => {
    const before = previous.current
    previous.current = chosen?.name
    if (chosen) {
      step.current
        ?.querySelector<HTMLElement>('select, input, button:not([aria-disabled="true"])')
        ?.focus()
    } else if (before && open) {
      body.current?.querySelector<HTMLElement>(`[data-kind="${before}"]`)?.focus()
    }
  }, [chosen, open])

  const close = () => {
    setSearch('')
    setChosen(undefined)
    setError(undefined)
    onClose()
  }

  const add = async (
    info: BlockInfo,
    tableId?: string,
    more: Pick<NewBlock, 'variable' | 'withFilter'> & { uses?: PageVariable } = {},
  ) => {
    setBusy(true)
    setError(undefined)
    try {
      const load = (id: string): Promise<Table> => queryClient.fetchQuery(tableOptions(id))
      const table = tableId ? await load(tableId) : undefined
      // Totals follow links from table to table; the others need no more than names.
      const all =
        info.name === 'totals'
          ? (await Promise.all(tables.map(({ id }) => load(id).catch(() => undefined)))).flatMap(
              (one) => one ?? [],
            )
          : (tables as unknown as Table[])
      onAdd({
        type: info.name,
        props: startProps({
          type: info.name,
          schema: info.schema as PropSchema,
          table,
          tables: all,
          variable: more.variable ?? more.uses,
          text,
        }),
        variable: more.variable,
        withFilter: more.withFilter,
      })
      close()
    } catch (problem) {
      setError(describeError(problem))
    } finally {
      setBusy(false)
    }
  }

  const choose = (info: BlockInfo) => {
    const schema = info.schema as PropSchema
    const only = tables.length === 1 ? tables[0]?.id : undefined
    if (info.name === 'filter' || needsRecord(schema)) setChosen(info)
    else if (!needsTable(info.name, schema)) void add(info)
    else if (only) void add(info, only)
    else setChosen(info)
  }

  const wanted = search.trim().toLowerCase()
  const listed = [...catalogue]
    .sort((a, b) => {
      const rank = (info: BlockInfo) =>
        (order.indexOf(info.name) + order.length + 1) % (order.length + 1)
      return rank(a) - rank(b)
    })
    .filter((info) =>
      [info.name, blockName(text, info.name), purposeOf(text, info), info.summary].some((words) =>
        words.toLowerCase().includes(wanted),
      ),
    )

  return (
    <Modal
      open={open}
      onClose={close}
      title={
        chosen
          ? fill(text.editorAddThis, { block: blockName(text, chosen.name) })
          : text.editorAddBlock
      }
      closeLabel={t.close}
      maxWidthClass="max-w-2xl"
    >
      {error ? (
        <p role="alert" className="mb-3 text-sm text-[var(--db-danger)]">
          {error}
        </p>
      ) : null}
      {!chosen ? (
        <div ref={body} className="space-y-3">
          <TextInput
            type="search"
            aria-label={text.editorSearchBlocks}
            placeholder={text.editorSearchBlocks}
            value={search}
            onChange={(event) => setSearch(event.target.value)}
          />
          <ul className="grid gap-1.5 sm:grid-cols-2">
            {listed.map((info) => {
              const Icon = icons[info.name] ?? SquareDashed
              return (
                <li key={info.name}>
                  <button
                    type="button"
                    data-kind={info.name}
                    aria-disabled={busy || undefined}
                    onClick={() => !busy && choose(info)}
                    className={`flex h-full w-full items-start gap-3 rounded-lg border border-[var(--db-border)] p-3 text-left hover:bg-[var(--db-surface-hover)] ${focusRing}`}
                  >
                    <Icon
                      size={18}
                      aria-hidden="true"
                      className="mt-0.5 shrink-0 text-[var(--db-accent)]"
                    />
                    <span>
                      <span className="block text-sm font-medium">
                        {blockName(text, info.name)}
                      </span>
                      <span className="block text-xs text-[var(--db-text-muted)]">
                        {purposeOf(text, info)}
                      </span>
                    </span>
                  </button>
                </li>
              )
            })}
          </ul>
          <p role="status" className="text-sm text-[var(--db-text-muted)]">
            {listed.length === 0 ? text.editorNoBlock : ''}
          </p>
        </div>
      ) : (
        <div className="space-y-4">
          <Button variant="quiet" onClick={() => setChosen(undefined)}>
            {text.editorOtherBlock}
          </Button>
          {/* Its name says what is added, as the focus moves into it. */}
          {/* biome-ignore lint/a11y/useSemanticElements: a fieldset is for the controls of a form */}
          <div
            ref={step}
            role="group"
            aria-label={fill(text.editorAddThis, { block: blockName(text, chosen.name) })}
          >
            {chosen.name === 'filter' ? (
              <ForFilter
                onUse={(uses) => void add(chosen, undefined, { uses })}
                onCreate={(variable) => void add(chosen, undefined, { variable })}
              />
            ) : needsRecord(chosen.schema as PropSchema) ? (
              <ForRecord busy={busy} onAdd={(tableId, more) => void add(chosen, tableId, more)} />
            ) : (
              <div>
                <p className="mb-2 text-sm font-medium">{text.editorWhichTable}</p>
                <ul className="grid gap-1.5 sm:grid-cols-2">
                  {tables.map((table) => (
                    <li key={table.id}>
                      <SoftButton
                        variant="quiet"
                        off={busy}
                        className="w-full !justify-start !py-2"
                        onClick={() => void add(chosen, table.id)}
                      >
                        <span className="truncate">{table.name}</span>
                      </SoftButton>
                    </li>
                  ))}
                </ul>
                {tables.length === 0 ? (
                  <p className="text-sm text-[var(--db-text-muted)]">{text.editorNoTables}</p>
                ) : null}
              </div>
            )}
          </div>
        </div>
      )}
    </Modal>
  )
}

/** What a filter sets: a variable the page has, or a new one. */
function ForFilter({
  onUse,
  onCreate,
}: {
  onUse: (variable: PageVariable) => void
  onCreate: (variable: PageVariable) => void
}) {
  const text = usePageText()
  const { variables } = useEditorKit()
  const usable = variables.filter((variable) => filterTypes.includes(variable.type))
  return (
    <div className="space-y-4">
      {usable.length > 0 ? (
        <div>
          <p className="mb-2 text-sm font-medium">{text.editorFilterExisting}</p>
          <div className="flex flex-wrap gap-2">
            {usable.map((variable) => (
              <Button key={variable.name} variant="quiet" onClick={() => onUse(variable)}>
                {variable.name}
              </Button>
            ))}
          </div>
        </div>
      ) : null}
      <div>
        <p className="mb-2 text-sm font-medium">{text.editorFilterNew}</p>
        <NewVariable types={filterTypes} onCreate={onCreate} />
      </div>
    </div>
  )
}

/** The table of the record, and what chooses the record. */
function ForRecord({
  busy,
  onAdd,
}: {
  busy: boolean
  onAdd: (
    tableId: string,
    more: Pick<NewBlock, 'variable' | 'withFilter'> & { uses?: PageVariable },
  ) => void
}) {
  const text = usePageText()
  const group = useId()
  const { tables, variables } = useEditorKit()
  const nameFor = useVariableName()
  const [tableId, setTableId] = useState(tables.length === 1 ? tables[0]?.id : undefined)
  const [picked, setPicked] = useState<How>()
  const [recordId, setRecordId] = useState<string>()
  const existing = variables.filter(
    (variable) => variable.type === 'record' && variable.tableId === tableId,
  )
  const how: How = picked ?? (existing[0] ? `use:${existing[0].name}` : 'filter')
  const choice = (value: How, label: string, help?: string) => (
    <label key={value} className="flex items-start gap-2 text-sm">
      <input
        type="radio"
        name={group}
        className="mt-1"
        checked={how === value}
        onChange={() => setPicked(value)}
      />
      <span>
        {label}
        {help ? <span className="block text-xs text-[var(--db-text-muted)]">{help}</span> : null}
      </span>
    </label>
  )
  const submit = () => {
    if (!tableId) return
    const uses = existing.find((variable) => how === `use:${variable.name}`)
    if (uses) {
      onAdd(tableId, { uses })
      return
    }
    const variable: PageVariable = { name: '', type: 'record', tableId }
    variable.name = nameFor(variable)
    if (how === 'fixed' && recordId) variable.default = recordId
    onAdd(tableId, { variable, withFilter: how === 'filter' })
  }
  return (
    <div className="space-y-4">
      <Row label={text.editorWhichTable}>
        <TablePicker
          required
          value={tableId}
          onChange={(id) => {
            setTableId(id)
            setPicked(undefined)
            setRecordId(undefined)
          }}
        />
      </Row>
      {tableId ? (
        <fieldset className="space-y-2">
          <legend className="mb-1 text-sm font-medium">{text.editorWhichRecord}</legend>
          {existing.map((variable) =>
            choice(`use:${variable.name}`, fill(text.editorRecordUse, { name: variable.name })),
          )}
          {choice('filter', text.editorRecordFilter, text.editorRecordFilterHelp)}
          {choice('fixed', text.editorRecordFixed)}
          {how === 'fixed' ? (
            <div className="ml-6">
              <RecordValue
                tableId={tableId}
                label={text.editorRecordFind}
                value={recordId ? [recordId] : []}
                onChange={(ids) => setRecordId(ids[0])}
              />
            </div>
          ) : null}
          {choice('later', text.editorRecordLater, text.editorRecordLaterHelp)}
        </fieldset>
      ) : null}
      <SoftButton off={busy} disabled={!tableId || (how === 'fixed' && !recordId)} onClick={submit}>
        {text.editorAdd}
      </SoftButton>
    </div>
  )
}
