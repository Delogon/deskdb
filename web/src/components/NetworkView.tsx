// The network view (M7-D11): the records around one record (or a small set the
// view's filter picks), drawn as a graph of at most 500 nodes. It never starts
// from the whole table. Nodes are named by their primary value and coloured by
// table or by a single select field; a click opens the record, a double click
// brings in the node's neighbours, and two nodes picked with Shift+click (or
// the checkboxes of the list) can be joined by their shortest path. The same
// graph is available as a list grouped by distance from the start, with every
// link written out, and every action works from the keyboard there. The
// drawing is a separate chunk (NetworkCanvas), loaded on first use.
import type { GridColumn } from '@deskdb/grid'
import { getSelectOptions } from '@deskdb/grid'
import { useQueries, useQuery } from '@tanstack/react-query'
import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from 'react'
import { describe as describeError, unwrap } from '../lib/api/errors'
import { type Filter, queryRecords } from '../lib/api/generated'
import { recordOptions, tableOptions, useTable, useTables } from '../lib/api/queries'
import {
  emptyGraph,
  type Graph,
  type GraphNode,
  layersOf,
  mergeGraph,
  NETWORK_NODE_CAP,
  neighboursOf,
  traverse,
} from '../lib/graph'
import { fill, useI18n } from '../lib/i18n'
import { primaryField } from '../lib/links'
import { SELECT_COLORS } from '../lib/selectColors'
import type { M7ViewProps } from './m7ViewProps'
import { RecordFinder } from './RecordFinder'

const NetworkCanvas = lazy(() => import('./NetworkCanvas'))

/** The settings of a network view. */
export interface NetworkSettings {
  startRecordIds?: string[]
  linkFieldIds?: string[]
  depth?: number
  colorFieldId?: string
}

/** What BasePage adds to the shared props for a network view. */
export interface NetworkViewProps extends M7ViewProps<NetworkSettings> {
  baseId: string
  /** The view's own filter and search: with no start record chosen, they pick the start set. */
  filter?: Filter
  search?: string
  /** Opens a record of another table: a network crosses tables. */
  onOpenIn: (tableId: string, recordId: string) => void
}

const MAX_START = 20
const COLOR_LOOKUPS = 100
const control =
  'inline-flex min-h-8 items-center gap-1.5 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-65'

export function NetworkView({
  baseId,
  name,
  tableId,
  config,
  locked,
  filter,
  search,
  onConfigChange,
  onOpen,
  onOpenIn,
}: NetworkViewProps) {
  const { t } = useI18n()
  const table = useTable(tableId)
  const bases = useTables(baseId)
  const everyTable = useQueries({
    queries: (bases.data ?? []).map((summary) => tableOptions(summary.id)),
  })
  const tableNames = useMemo(
    () => new Map((bases.data ?? []).map((summary) => [summary.id, summary.name])),
    [bases.data],
  )
  const tableName = useCallback(
    (id: string) => tableNames.get(id) ?? t.networkUnknownTable,
    [tableNames, t.networkUnknownTable],
  )
  const tableOrder = useMemo(() => (bases.data ?? []).map((summary) => summary.id), [bases.data])
  const primary = primaryField(table.data)
  const linkFields = useMemo(
    () =>
      everyTable.flatMap((query) =>
        (query.data?.fields ?? [])
          .filter((field) => field.type === 'link')
          .map((field) => ({ id: field.id, label: `${query.data?.name ?? ''}: ${field.name}` })),
      ),
    [everyTable],
  )
  const colorFields = useMemo(
    () => (table.data?.fields ?? []).filter((field) => field.type === 'singleSelect'),
    [table.data?.fields],
  )

  const depth = config?.depth ?? 2
  const chosenLinks = config?.linkFieldIds?.length ? config.linkFieldIds : undefined
  const change = (next: NetworkSettings) => {
    if (!locked) onConfigChange({ ...config, ...next })
  }

  // The start: the chosen records, or what the view's filter and search pick.
  const picked = config?.startRecordIds ?? []
  const filtered = Boolean(filter) || Boolean(search)
  const startSet = useQuery({
    queryKey: ['network-start', tableId, filter, search, primary?.id],
    queryFn: async () => {
      const page = await unwrap(
        queryRecords({
          path: { tableId },
          body: {
            limit: MAX_START,
            filter,
            search: search || undefined,
            searchFieldIds: search && primary ? [primary.id] : undefined,
            fieldIds: [],
          },
        }),
      )
      return {
        ids: (page.records ?? []).map((record) => record.id),
        more: Boolean(page.nextCursor),
      }
    },
    enabled: picked.length === 0 && filtered,
  })
  const starts = picked.length ? picked : (startSet.data?.ids ?? [])

  const walk = useQuery({
    queryKey: ['network', baseId, tableId, starts, chosenLinks, depth],
    queryFn: () =>
      traverse(baseId, {
        mode: 'neighbours',
        tableId,
        start: starts,
        linkFieldIds: chosenLinks,
        maxDepth: depth,
        limit: NETWORK_NODE_CAP,
      }),
    enabled: starts.length > 0,
    retry: false,
  })

  const [graph, setGraph] = useState<Graph>(emptyGraph)
  const [selected, setSelected] = useState<string[]>([])
  const [highlighted, setHighlighted] = useState<ReadonlySet<string>>(new Set())
  const [asList, setAsList] = useState(false)
  const [notice, setNotice] = useState<{ text: string; error: boolean }>()
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    setGraph(walk.data ? mergeGraph(emptyGraph(), walk.data) : emptyGraph())
    setSelected([])
    setHighlighted(new Set())
    setNotice(undefined)
  }, [walk.data])

  const nodes = useMemo(() => [...graph.nodes.values()], [graph.nodes])
  const startIds = useMemo(() => new Set(starts), [starts])
  const open = (node: GraphNode) =>
    node.tableId === tableId ? onOpen(node.id) : onOpenIn(node.tableId, node.id)

  // The colour of a node: its table, or the option of the select field for
  // records of this view's table (read one by one, up to a hundred of them).
  const colorField = colorFields.find((field) => field.id === config?.colorFieldId)
  const lookups = useQueries({
    queries: colorField
      ? nodes
          .filter((node) => node.tableId === tableId)
          .slice(0, COLOR_LOOKUPS)
          .map((node) => recordOptions(tableId, node.id))
      : [],
  })
  const optionColors = useMemo(() => {
    const byOption = new Map<string, string>()
    for (const option of getSelectOptions(colorField?.options as GridColumn['options'])) {
      if (option.color) byOption.set(option.id, option.color)
    }
    const byRecord = new Map<string, string>()
    for (const query of lookups) {
      const record = query.data
      const value = colorField && record?.values?.[colorField.id]
      const color = typeof value === 'string' ? byOption.get(value) : undefined
      if (record && color) byRecord.set(record.id, color)
    }
    return byRecord
  }, [colorField, lookups])
  const colorOf = useCallback(
    (node: GraphNode) => {
      const own = optionColors.get(node.id)
      if (own) return own
      const index = Math.max(0, tableOrder.indexOf(node.tableId))
      return SELECT_COLORS[index % SELECT_COLORS.length]?.hex ?? '#3b6ded'
    },
    [optionColors, tableOrder],
  )

  const expand = useCallback(
    async (node: GraphNode) => {
      setBusy(true)
      setNotice(undefined)
      try {
        const result = await traverse(baseId, {
          mode: 'neighbours',
          tableId: node.tableId,
          start: [node.id],
          linkFieldIds: chosenLinks,
          maxDepth: 1,
          limit: 200,
        })
        setGraph((current) => mergeGraph(current, result, node.depth))
        setNotice({
          text: fill(t.networkExpanded, {
            name: node.label,
            count: Math.max(0, (result.nodes?.length ?? 1) - 1),
          }),
          error: false,
        })
      } catch (error) {
        setNotice({ text: describeError(error), error: true })
      } finally {
        setBusy(false)
      }
    },
    [baseId, chosenLinks, t.networkExpanded],
  )

  const toggleSelect = useCallback((node: GraphNode) => {
    setSelected((current) =>
      current.includes(node.id)
        ? current.filter((id) => id !== node.id)
        : [...current, node.id].slice(-2),
    )
    setHighlighted(new Set())
  }, [])

  const showPath = async () => {
    const [from, to] = selected.map((id) => graph.nodes.get(id))
    if (!from || !to) return
    setBusy(true)
    setNotice(undefined)
    try {
      const result = await traverse(baseId, {
        mode: 'path',
        tableId: from.tableId,
        start: [from.id],
        to: to.id,
        linkFieldIds: chosenLinks,
      })
      if (!result.found) {
        setHighlighted(new Set())
        setNotice({
          text: fill(result.truncated ? t.networkNoPathCut : t.networkNoPath, {
            from: from.label,
            to: to.label,
          }),
          error: false,
        })
        return
      }
      setGraph((current) => mergeGraph(current, result, from.depth))
      setHighlighted(new Set(result.path ?? []))
      const labels = (result.path ?? []).map(
        (id) => result.nodes?.find((node) => node.id === id)?.label ?? id,
      )
      setNotice({ text: fill(t.networkPath, { path: labels.join(' → ') }), error: false })
    } catch (error) {
      setNotice({ text: describeError(error), error: true })
    } finally {
      setBusy(false)
    }
  }

  const addStart = (id: string) => {
    if (picked.includes(id) || picked.length >= MAX_START) return
    change({ startRecordIds: [...picked, id] })
  }
  const labelOfStart = (id: string) => graph.nodes.get(id)?.label ?? id

  const neighbours = useMemo(() => neighboursOf(graph), [graph])
  const layers = useMemo(() => layersOf(graph), [graph])
  const cut = graph.capped || (graph.truncated && nodes.length >= NETWORK_NODE_CAP)
  const partial = graph.truncated && !cut

  return (
    <section aria-label={name} className="flex min-h-0 flex-1 flex-col">
      <div className="flex flex-wrap items-center gap-2 border-b border-[var(--db-border)] px-3 py-2">
        {!locked ? (
          <RecordFinder
            tableId={tableId}
            primaryId={primary?.id}
            label={t.networkAddStart}
            onPick={(record) => addStart(record.id)}
          />
        ) : null}
        <label className="flex items-center gap-1.5 text-xs">
          {t.networkDepth}
          <select
            value={depth}
            disabled={locked}
            onChange={(event) => change({ depth: Number(event.target.value) })}
            className="min-h-8 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2 text-xs"
          >
            {[1, 2, 3].map((n) => (
              <option key={n} value={n}>
                {n}
              </option>
            ))}
          </select>
        </label>
        <label className="flex items-center gap-1.5 text-xs">
          {t.networkColorBy}
          <select
            value={config?.colorFieldId ?? ''}
            disabled={locked}
            onChange={(event) => change({ colorFieldId: event.target.value || undefined })}
            className="min-h-8 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2 text-xs"
          >
            <option value="">{t.networkColorTable}</option>
            {colorFields.map((field) => (
              <option key={field.id} value={field.id}>
                {field.name}
              </option>
            ))}
          </select>
        </label>
        {linkFields.length > 0 ? (
          <details className="relative text-xs">
            <summary className={`${control} cursor-pointer list-none`}>
              {chosenLinks
                ? fill(t.networkLinksSome, { count: chosenLinks.length })
                : t.networkLinksAll}
            </summary>
            <fieldset className="absolute z-20 mt-1 max-h-64 w-64 overflow-auto rounded-md border border-[var(--db-border)] bg-[var(--db-surface-elevated)] p-2 shadow-lg">
              <legend className="sr-only">{t.networkLinkFields}</legend>
              {linkFields.map((field) => (
                <label key={field.id} className="flex items-center gap-2 py-1">
                  <input
                    type="checkbox"
                    disabled={locked}
                    checked={chosenLinks ? chosenLinks.includes(field.id) : false}
                    onChange={(event) => {
                      const current = chosenLinks ?? []
                      const next = event.target.checked
                        ? [...current, field.id]
                        : current.filter((id) => id !== field.id)
                      change({ linkFieldIds: next })
                    }}
                  />
                  {field.label}
                </label>
              ))}
              <p className="mt-1 text-[var(--db-text-muted)]">{t.networkLinksNoneMeansAll}</p>
            </fieldset>
          </details>
        ) : null}
        <button
          type="button"
          className={control}
          aria-pressed={asList}
          onClick={() => setAsList(!asList)}
        >
          {asList ? t.networkShowDrawing : t.networkShowList}
        </button>
        <button
          type="button"
          className={control}
          disabled={selected.length !== 2 || busy}
          onClick={() => void showPath()}
        >
          {t.networkPathBetween}
        </button>
      </div>

      {picked.length > 0 ? (
        <ul
          className="flex flex-wrap gap-1.5 px-3 py-1.5 text-xs"
          aria-label={t.networkStartRecords}
        >
          {picked.map((id) => (
            <li
              key={id}
              className="inline-flex items-center gap-1 rounded-full bg-[var(--db-surface-muted)] px-2 py-0.5"
            >
              {labelOfStart(id)}
              {!locked ? (
                <button
                  type="button"
                  aria-label={fill(t.networkRemoveStart, { name: labelOfStart(id) })}
                  className="rounded px-1 hover:bg-[var(--db-surface-hover)]"
                  onClick={() => change({ startRecordIds: picked.filter((other) => other !== id) })}
                >
                  ×
                </button>
              ) : null}
            </li>
          ))}
        </ul>
      ) : null}

      <div className="px-3 text-xs" role="status" aria-live="polite">
        {notice ? (
          <p
            className={
              notice.error
                ? 'py-1 text-[var(--db-danger,#da3636)]'
                : 'py-1 text-[var(--db-text-muted)]'
            }
            role={notice.error ? 'alert' : undefined}
          >
            {notice.text}
          </p>
        ) : null}
        {cut ? <p className="py-1">{fill(t.networkCapped, { count: NETWORK_NODE_CAP })}</p> : null}
        {partial ? <p className="py-1 text-[var(--db-text-muted)]">{t.networkPartial}</p> : null}
        {picked.length >= MAX_START ? (
          <p className="py-1 text-[var(--db-text-muted)]">
            {fill(t.networkStartLimit, { count: MAX_START })}
          </p>
        ) : null}
        {picked.length === 0 && startSet.data?.more ? (
          <p className="py-1 text-[var(--db-text-muted)]">
            {fill(t.networkStartCut, { count: MAX_START })}
          </p>
        ) : null}
        {walk.error ? (
          <p role="alert" className="py-1 text-[var(--db-danger,#da3636)]">
            {describeError(walk.error)}
          </p>
        ) : null}
      </div>

      {starts.length === 0 ? (
        <p className="p-6 text-sm text-[var(--db-text-muted)]">
          {filtered && startSet.isSuccess ? t.networkNothingMatches : t.networkChooseStart}
        </p>
      ) : walk.isPending || !table.data ? (
        <p role="status" className="p-6 text-sm text-[var(--db-text-muted)]">
          {t.loading}
        </p>
      ) : asList ? (
        <div className="min-h-0 flex-1 overflow-auto p-3">
          <ListOfNodes
            layers={layers}
            neighbours={neighbours}
            tableName={tableName}
            selected={selected}
            starts={startIds}
            highlighted={highlighted}
            busy={busy}
            onOpen={open}
            onExpand={(node) => void expand(node)}
            onToggleSelect={toggleSelect}
          />
        </div>
      ) : (
        <Suspense fallback={<p className="p-6 text-sm">{t.loading}</p>}>
          <NetworkCanvas
            nodes={nodes}
            edges={graph.edges}
            colorOf={colorOf}
            tableName={tableName}
            highlighted={highlighted}
            selected={new Set(selected)}
            starts={startIds}
            labels={{
              name: fill(t.networkDrawingName, { name, count: nodes.length }),
              hint: t.networkDrawingHint,
              node: (label, table, links, picked) =>
                fill(picked ? t.networkNodeSelected : t.networkNode, {
                  label,
                  table,
                  count: links,
                }),
            }}
            onOpen={open}
            onExpand={(node) => void expand(node)}
            onToggleSelect={toggleSelect}
          />
        </Suspense>
      )}
    </section>
  )
}

interface ListProps {
  layers: { depth: number; nodes: GraphNode[] }[]
  neighbours: Map<string, GraphNode[]>
  tableName: (id: string) => string
  selected: readonly string[]
  starts: ReadonlySet<string>
  highlighted: ReadonlySet<string>
  busy: boolean
  onOpen: (node: GraphNode) => void
  onExpand: (node: GraphNode) => void
  onToggleSelect: (node: GraphNode) => void
}

/** The graph as text: nodes grouped by distance from the start, each with the nodes it is linked to. */
function ListOfNodes({
  layers,
  neighbours,
  tableName,
  selected,
  starts,
  highlighted,
  busy,
  onOpen,
  onExpand,
  onToggleSelect,
}: ListProps) {
  const { t } = useI18n()
  return (
    <div className="space-y-4">
      {layers.map((layer) => (
        <section key={layer.depth} aria-labelledby={`network-layer-${layer.depth}`}>
          <h3 id={`network-layer-${layer.depth}`} className="mb-1 text-xs font-semibold">
            {layer.depth === 0
              ? t.networkLayerStart
              : fill(t.networkLayer, { distance: layer.depth })}{' '}
            <span className="font-normal text-[var(--db-text-muted)]">({layer.nodes.length})</span>
          </h3>
          <ul className="space-y-1">
            {layer.nodes.map((node) => {
              const linked = neighbours.get(node.id) ?? []
              return (
                <li
                  key={node.id}
                  className={`rounded-md border border-[var(--db-border-subtle)] p-2 text-sm ${highlighted.has(node.id) ? 'border-[var(--db-accent)]' : ''}`}
                >
                  <div className="flex flex-wrap items-center gap-2">
                    <label className="flex items-center gap-1.5">
                      <input
                        type="checkbox"
                        checked={selected.includes(node.id)}
                        onChange={() => onToggleSelect(node)}
                        aria-label={fill(t.networkSelectForPath, { name: node.label })}
                      />
                    </label>
                    <span className="font-medium">{node.label}</span>
                    <span className="text-xs text-[var(--db-text-muted)]">
                      {tableName(node.tableId)}
                      {starts.has(node.id) ? ` · ${t.networkIsStart}` : ''}
                    </span>
                    <button type="button" className={control} onClick={() => onOpen(node)}>
                      {t.networkOpenRecord}
                      <span className="sr-only"> {node.label}</span>
                    </button>
                    <button
                      type="button"
                      className={control}
                      disabled={busy}
                      onClick={() => onExpand(node)}
                    >
                      {t.networkExpand}
                      <span className="sr-only"> {node.label}</span>
                    </button>
                  </div>
                  <p className="mt-1 text-xs text-[var(--db-text-muted)]">
                    {linked.length
                      ? fill(t.networkLinkedTo, {
                          names: linked.map((other) => other.label).join(', '),
                        })
                      : t.networkNoLinks}
                  </p>
                </li>
              )
            })}
          </ul>
        </section>
      ))}
    </div>
  )
}

export default NetworkView
