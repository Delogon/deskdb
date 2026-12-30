// The side panel of one block: its properties, and its place on the grid.
import { useQueries, useQueryClient } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { flushSync } from 'react-dom'
import { Button, TextInput } from '../../../components/ui'
import type { Table } from '../../../lib/api/generated'
import type { PageBlock, PageProblem, PageVariable } from '../../../lib/api/pages'
import { tableOptions } from '../../../lib/api/queries'
import { usePageText } from '../../../locales/pages'
import { type BlockKit, BlockKitContext, useEditorKit } from './context'
import { startProps } from './defaults'
import type { Rect } from './grid'
import { tidy } from './hints'
import { Group, Problems, Row } from './Row'
import { ObjectFields } from './SchemaForm'
import { isAbout, type PropSchema, type Props, withoutTable } from './schema'

/** The ids of all tables that a block names. */
function tablesIn(value: unknown, schema: PropSchema | undefined, out = new Set<string>()) {
  if (Array.isArray(value)) for (const item of value) tablesIn(item, schema?.items, out)
  else if (value && typeof value === 'object') {
    for (const [name, item] of Object.entries(value)) {
      tablesIn(item, schema?.properties?.[name], out)
    }
  } else if (typeof value === 'string' && schema?.['x-ref'] === 'table') out.add(value)
  return out
}

/**
 * The properties after a property named another table. What was about the old
 * one goes, and starts again as in a new block.
 */
export function withTable(
  schema: PropSchema,
  props: Props,
  name: string,
  before: Props,
  fresh: Props,
): Props {
  const next: Props = {}
  for (const [key, prop] of Object.entries(schema.properties ?? {})) {
    const own = props[key]
    if (key === name) next[key] = own
    else if (isAbout(prop, name)) next[key] = withoutTable(own, prop, name) ?? fresh[key]
    // A title that nobody wrote follows the table, and so do the tables that it leads to.
    else if (own === before[key] || prop['x-ref'] === 'table') next[key] = fresh[key] ?? own
    else next[key] = own
  }
  return Object.fromEntries(Object.entries(next).filter(([, value]) => value !== undefined))
}

export function BlockForm({
  block,
  schema,
  problems,
  revision,
  onProps,
  onPlace,
}: {
  block: PageBlock
  schema: PropSchema | undefined
  problems: readonly PageProblem[]
  revision: number
  onProps: (props: Props, key?: string) => void
  onPlace: (rect: Rect) => void
}) {
  const text = usePageText()
  const queryClient = useQueryClient()
  const { tables: summaries, variables } = useEditorKit()
  const ids = [...tablesIn(block.props, schema)]
  // The loaded tables only: one that is gone fails, and the problems say so.
  const tables = useQueries({
    queries: ids.map((id) => ({ ...tableOptions(id), retry: false })),
    combine: (results) => results.flatMap((result) => result.data ?? []),
  })
  const kit = useMemo<BlockKit>(
    () => ({
      blockId: block.id,
      revision,
      problems,
      tables: new Map(tables.map((table) => [table.id, table])),
      field: (id) =>
        tables.flatMap((table) => table.fields ?? []).find((candidate) => candidate.id === id),
    }),
    [block.id, revision, problems, tables],
  )

  const changeTable = async (props: Props, name: string) => {
    const load = (id: unknown): Promise<Table | undefined> =>
      typeof id === 'string'
        ? queryClient.fetchQuery(tableOptions(id)).catch(() => undefined)
        : Promise.resolve(undefined)
    const [before, table] = await Promise.all([load(block.props[name]), load(props[name])])
    const all =
      block.type === 'totals'
        ? (await Promise.all(summaries.map(({ id }) => load(id)))).flatMap((one) => one ?? [])
        : []
    const start = (of: Table | undefined): Props => {
      if (!schema || name !== 'tableId') return {}
      const variable: PageVariable | undefined = variables.find(
        (candidate) => candidate.type === 'record' && candidate.tableId === of?.id,
      )
      return startProps({ type: block.type, schema, table: of, tables: all, variable, text })
    }
    const fresh = start(table)
    const next = schema ? withTable(schema, props, name, start(before), fresh) : props
    // The variable of the old table holds no record of the new one.
    if (name === 'tableId') {
      for (const key of ['record', 'select']) {
        const chosen = variables.find((variable) => variable.name === next[key])
        if (chosen && chosen.tableId !== props.tableId) {
          if (key === 'record' && fresh.record) next[key] = fresh.record
          else delete next[key]
        }
      }
    }
    onProps(next)
  }

  const place = (key: 'x' | 'y' | 'w' | 'h', label: string, shift: number, most: number) => (
    <Row label={label} problems={problems.filter((problem) => problem.path === key)}>
      <NumberInput
        value={block[key] + shift}
        max={most}
        onApply={(value) =>
          onPlace({ x: block.x, y: block.y, w: block.w, h: block.h, [key]: value - shift })
        }
      />
    </Row>
  )
  const properties = Object.keys(schema?.properties ?? {})
  // What no control below shows: a problem of the block as a whole.
  const other = problems.filter(({ path = '' }) => {
    const [, name = ''] = /^props\.([A-Za-z]+)/.exec(path) ?? []
    return !['x', 'y', 'w', 'h'].includes(path) && !properties.includes(name)
  })

  return (
    <BlockKitContext.Provider value={kit}>
      <div className="space-y-4">
        <Problems list={other} />
        {schema ? (
          <ObjectFields
            path="props"
            hint={block.type}
            schema={schema}
            value={block.props}
            root={block.props}
            scope={{}}
            onChange={(props, key) => {
              const name = key.replace(/^props\./, '')
              const changed = schema.properties?.[name]
              if (
                changed?.['x-ref'] === 'table' &&
                props[name] &&
                props[name] !== block.props[name]
              )
                void changeTable(props, name)
              else onProps(tidy(block.type, props, kit.field), `${block.id}:${key}`)
            }}
          />
        ) : null}
        {schema && properties.length === 0 ? (
          <p className="text-sm text-[var(--db-text-muted)]">{text.editorNoProps}</p>
        ) : null}
        <Group label={text.editorPlace}>
          <div className="grid grid-cols-2 gap-3">
            {place('x', text.editorColumn, 1, 12)}
            {place('y', text.editorRow, 1, 1001)}
            {place('w', text.editorWidth, 0, 12)}
            {place('h', text.editorHeight, 0, 40)}
          </div>
        </Group>
      </div>
    </BlockKitContext.Provider>
  )
}

/**
 * A whole number from 1. It is applied when the field is left or with Enter:
 * the "1" of a "12" on the way would move the other blocks.
 */
function NumberInput({
  value,
  max,
  onApply,
  ...wiring
}: {
  value: number
  max: number
  onApply: (value: number) => void
}) {
  const [draft, setDraft] = useState<string>()
  const apply = () => {
    if (draft === undefined) return
    setDraft(undefined)
    const next = Math.min(max, Math.max(1, Math.round(Number(draft))))
    if (draft.trim() !== '' && Number.isFinite(next) && next !== value) onApply(next)
  }
  return (
    <TextInput
      {...wiring}
      type="number"
      min={1}
      max={max}
      value={draft ?? String(value)}
      onChange={(event) => setDraft(event.target.value)}
      onBlur={apply}
      onKeyDown={(event) => {
        if (event.key === 'Enter') apply()
        // Saving takes what is typed along.
        else if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 's') {
          flushSync(apply)
        } else if (event.key === 'Escape' && draft !== undefined) {
          event.preventDefault()
          event.stopPropagation()
          setDraft(undefined)
        }
      }}
    />
  )
}

export function BlockActions({
  onDuplicate,
  onRemove,
}: {
  onDuplicate: () => void
  onRemove: () => void
}) {
  const text = usePageText()
  return (
    <div className="flex flex-wrap gap-2 border-t border-[var(--db-border-subtle)] pt-4">
      <Button variant="quiet" onClick={onDuplicate}>
        {text.editorDuplicate}
      </Button>
      <Button variant="danger" className="!py-1.5" onClick={onRemove}>
        {text.editorRemove}
      </Button>
    </div>
  )
}
