// The tree view: the records of a table with a hierarchy field as an
// indented, collapsible outline with the view's columns beside it, in the ARIA
// tree grid pattern (rows take the focus; the arrow keys walk and fold them).
// Only the branches that are open are read, a page at a time, from the records
// API; the number of records below a closed branch comes from the traversal
// API. A record is moved under another by dragging it, or with the "Move to"
// dialog, which is the way for keyboard and screen reader.
import type { GridColumn } from '@deskdb/grid'
import { ChevronDown, ChevronRight, GripVertical } from 'lucide-react'
import { type DragEvent, type KeyboardEvent, useEffect, useMemo, useRef, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import type { Filter, Sort } from '../lib/api/generated'
import { type Field, type Table, useTable, useUpdateRecords } from '../lib/api/queries'
import { fill, useI18n } from '../lib/i18n'
import { primaryField } from '../lib/links'
import { useLinkLabels } from '../lib/useLinks'
import { ROOT, type TreeQuery, useTree } from '../lib/useTree'
import { useCellRegistry } from '../pages/base/useCellRegistry'
import { FieldValue, isEmptyValue } from './FieldValue'
import { Modal } from './Modal'
import { type FoundRecord, RecordFinder } from './RecordFinder'
import type { ViewKindProps } from './viewKindProps'

/** The settings of a tree view. */
export interface TreeSettings {
  hierarchyFieldId?: string
}

/** What BasePage adds to the shared props for a tree view. */
export interface TreeViewProps extends ViewKindProps<TreeSettings> {
  baseId: string
  /** The view's own filter and sorts: they decide who is shown and in which order among siblings. */
  filter?: Filter
  sorts?: Sort[]
  users?: readonly { id: string; name: string; email?: string }[]
  canWrite: boolean
}

const control =
  'inline-flex min-h-8 items-center gap-1.5 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-65'

type Line =
  | { kind: 'node'; id: string; parent: string; level: number; index: number; size: number }
  | { kind: 'more'; parent: string; level: number }
  | { kind: 'wait'; parent: string; level: number; failed?: string }

export function hierarchyFields(fields: readonly Field[] | undefined): Field[] {
  return (fields ?? []).filter((field) => field.type === 'link' && field.link?.hierarchy)
}

export function TreeView(props: TreeViewProps) {
  const { t } = useI18n()
  const table = useTable(props.tableId)
  const candidates = hierarchyFields(table.data?.fields ?? undefined)
  const chosen =
    candidates.find((field) => field.id === props.config?.hierarchyFieldId) ?? candidates[0]
  if (!table.data) {
    return (
      <p role="status" className="p-6 text-sm text-[var(--db-text-muted)]">
        {t.loading}
      </p>
    )
  }
  if (!chosen) {
    return (
      <section aria-label={props.name} className="p-6 text-sm text-[var(--db-text-muted)]">
        <p>{t.treeNoHierarchy}</p>
      </section>
    )
  }
  const columns = props.fields.filter((field) => field.id !== chosen.id)
  const signature = JSON.stringify([
    props.tableId,
    chosen.id,
    props.filter,
    props.sorts,
    columns.map(({ id }) => id),
  ])
  return (
    <TreeBody
      key={signature}
      {...props}
      hierarchy={chosen}
      candidates={candidates}
      table={table.data}
      columns={columns}
    />
  )
}

interface BodyProps extends TreeViewProps {
  hierarchy: Field
  candidates: Field[]
  table: Table
  columns: GridColumn[]
}

function TreeBody({
  baseId,
  name,
  tableId,
  locked,
  canWrite,
  filter,
  sorts,
  users,
  hierarchy,
  candidates,
  table,
  columns,
  onConfigChange,
  onOpen,
}: BodyProps) {
  const { t } = useI18n()
  const tableFields = useMemo(() => table.fields ?? [], [table.fields])
  const primary = primaryField(table)
  const shown = useMemo(() => columns.filter((column) => !column.isPrimary), [columns])
  const query = useMemo<TreeQuery>(
    () => ({
      baseId,
      tableId,
      fieldId: hierarchy.id,
      fieldIds: [...new Set([...(primary ? [primary.id] : []), ...columns.map(({ id }) => id)])],
      filter,
      sorts,
    }),
    [baseId, tableId, hierarchy.id, primary, columns, filter, sorts],
  )
  const tree = useTree(query)
  const { state } = tree
  const update = useUpdateRecords(tableId)
  const [focus, setFocus] = useState<string>()
  const [dragged, setDragged] = useState<string>()
  const [over, setOver] = useState<string>()
  const [moving, setMoving] = useState<string>()
  const [notice, setNotice] = useState<{ text: string; error: boolean }>()
  const [announce, setAnnounce] = useState('')
  const grid = useRef<HTMLTableElement>(null)
  const canMove = canWrite && !locked && !hierarchy.readOnly

  // What linked records in the other columns are called.
  const cellRegistry = useCellRegistry(tableId)
  const loaded = useMemo(() => Object.values(state.records), [state.records])
  const shownFields = useMemo(
    () => tableFields.filter((field) => shown.some((column) => column.id === field.id)),
    [tableFields, shown],
  )
  const linkLabels = useLinkLabels({
    tableId,
    fields: shownFields,
    records: loaded,
    untitled: t.viewUntitled,
    users,
  })
  const shownColumns = useMemo(
    () =>
      shown.map((column) =>
        linkLabels[column.id] ? { ...column, linkLabels: linkLabels[column.id] } : column,
      ),
    [shown, linkLabels],
  )

  const labelOf = (id: string) => {
    const value = primary ? state.records[id]?.values?.[primary.id] : undefined
    return value == null || value === '' ? t.viewUntitled : String(value)
  }

  // The visible lines, from the roots down through the open branches.
  const lines = useMemo(() => {
    const out: Line[] = []
    const walk = (parent: string, level: number, seen: Set<string>) => {
      const branch = state.branches[parent]
      if (!branch || branch.status === 'loading') {
        if (!branch?.ids.length) out.push({ kind: 'wait', parent, level })
      }
      if (!branch) return
      branch.ids.forEach((id, index) => {
        if (seen.has(id)) return
        out.push({ kind: 'node', id, parent, level, index, size: branch.ids.length })
        if (state.open[id]) walk(id, level + 1, new Set(seen).add(id))
      })
      if (branch.status === 'error') {
        out.push({ kind: 'wait', parent, level, failed: branch.error })
      } else if (branch.more) {
        out.push({ kind: 'more', parent, level })
      }
    }
    walk(ROOT, 1, new Set())
    return out
  }, [state.branches, state.open])

  const key = (line: Line) => (line.kind === 'node' ? line.id : `${line.kind}:${line.parent}`)
  const focusKey =
    focus && lines.some((line) => key(line) === focus) ? focus : lines[0] && key(lines[0])

  // Moves the focus to a row and the browser's focus with it.
  const focusRow = (target: string | undefined) => {
    if (!target) return
    setFocus(target)
    requestAnimationFrame(() => {
      grid.current?.querySelector<HTMLElement>(`[data-row="${CSS.escape(target)}"]`)?.focus()
    })
  }

  const childrenKnown = (id: string) => {
    const count = state.counts[id]
    const branch = state.branches[id]
    if (branch?.status === 'ready') return branch.ids.length > 0 || branch.more
    if (count) return count.n > 0
    return true
  }

  const move = async (id: string, parent: string | null) => {
    if (id === parent) return
    try {
      await update.mutateAsync([{ id, values: { [hierarchy.id]: parent ? [parent] : null } }])
      await tree.reload()
      setNotice({
        text: parent
          ? fill(t.treeMoved, { name: labelOf(id), parent: labelOf(parent) })
          : fill(t.treeMovedToTop, { name: labelOf(id) }),
        error: false,
      })
      if (parent && !state.open[parent]) tree.toggle(parent)
      focusRow(id)
    } catch (error) {
      setNotice({ text: describeError(error), error: true })
    }
  }

  const reveal = async (record: FoundRecord) => {
    setNotice(undefined)
    const found = await tree.reveal(record.id)
    if (found) {
      setAnnounce(fill(t.treeRevealed, { name: record.label }))
      focusRow(record.id)
    } else setNotice({ text: fill(t.treeNotInTree, { name: record.label }), error: true })
  }

  const onKeyDown = (event: KeyboardEvent<HTMLElement>, line: Line, at: number) => {
    if (event.target !== event.currentTarget) return
    const go = (index: number) => {
      const next = lines[Math.max(0, Math.min(lines.length - 1, index))]
      if (next) focusRow(key(next))
    }
    switch (event.key) {
      case 'ArrowDown':
        go(at + 1)
        break
      case 'ArrowUp':
        go(at - 1)
        break
      case 'Home':
        go(0)
        break
      case 'End':
        go(lines.length - 1)
        break
      case 'PageDown':
        go(at + 10)
        break
      case 'PageUp':
        go(at - 10)
        break
      case 'ArrowRight':
        if (line.kind !== 'node') break
        if (!state.open[line.id]) {
          if (childrenKnown(line.id)) tree.toggle(line.id)
        } else go(at + 1)
        break
      case 'ArrowLeft':
        if (line.kind !== 'node') {
          const parent = lines.findIndex((l) => l.kind === 'node' && l.id === line.parent)
          if (parent >= 0) go(parent)
        } else if (state.open[line.id]) tree.toggle(line.id)
        else {
          const parent = lines.findIndex((l) => l.kind === 'node' && l.id === line.parent)
          if (parent >= 0) go(parent)
        }
        break
      case 'Enter':
        if (line.kind === 'node') onOpen(line.id)
        else if (line.kind === 'more') tree.more(line.parent)
        break
      case ' ':
        if (line.kind === 'node') {
          if (childrenKnown(line.id)) tree.toggle(line.id)
        } else if (line.kind === 'more') tree.more(line.parent)
        break
      case '*':
        if (line.kind === 'node') {
          for (const sibling of lines) {
            if (
              sibling.kind === 'node' &&
              sibling.parent === line.parent &&
              !state.open[sibling.id]
            )
              tree.toggle(sibling.id)
          }
        }
        break
      case 'm':
      case 'M':
        if (line.kind === 'node' && canMove) setMoving(line.id)
        break
      default:
        return
    }
    event.preventDefault()
  }

  const drop = (event: DragEvent, target: string | null) => {
    event.preventDefault()
    const id = dragged
    setDragged(undefined)
    setOver(undefined)
    if (id && id !== target) void move(id, target)
  }

  // Keep the focused row's record in view for the roving tab stop after a reload.
  useEffect(() => {
    if (focus && !lines.some((line) => key(line) === focus)) setFocus(undefined)
  })

  const roots = state.branches[ROOT]
  const picker = (
    <RecordFinder
      tableId={tableId}
      primaryId={primary?.id}
      label={t.treeFind}
      filter={filter}
      onPick={(record) => void reveal(record)}
    />
  )

  return (
    <section aria-label={name} className="flex min-h-0 flex-1 flex-col">
      <div className="flex flex-wrap items-center gap-2 border-b border-[var(--db-border)] px-3 py-2">
        {picker}
        {candidates.length > 1 ? (
          <label className="flex items-center gap-1.5 text-xs">
            {t.treeHierarchyField}
            <select
              value={hierarchy.id}
              disabled={locked}
              onChange={(event) => onConfigChange({ hierarchyFieldId: event.target.value })}
              className="min-h-8 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2 text-xs"
            >
              {candidates.map((field) => (
                <option key={field.id} value={field.id}>
                  {field.name}
                </option>
              ))}
            </select>
          </label>
        ) : null}
        <span className="text-xs text-[var(--db-text-muted)]">{t.treeHint}</span>
        {dragged && canMove ? (
          <button
            type="button"
            className={control}
            onDragOver={(event) => event.preventDefault()}
            onDrop={(event) => drop(event, null)}
          >
            {t.treeDropToTop}
          </button>
        ) : null}
      </div>
      {notice ? (
        <p
          role={notice.error ? 'alert' : 'status'}
          className={`px-3 py-1.5 text-xs ${notice.error ? 'text-[var(--db-danger,#da3636)]' : 'text-[var(--db-text-muted)]'}`}
        >
          {notice.text}
        </p>
      ) : null}
      <p className="sr-only" role="status">
        {announce}
      </p>
      <div className="min-h-0 flex-1 overflow-auto">
        <table
          ref={grid}
          // biome-ignore lint/a11y/noNoninteractiveElementToInteractiveRole: the ARIA tree grid pattern
          role="treegrid"
          aria-label={name}
          aria-rowcount={lines.length + 1}
          aria-colcount={1 + shownColumns.length + (canMove ? 1 : 0)}
          className="w-full min-w-max border-collapse text-left text-sm"
        >
          <thead className="sticky top-0 z-10 bg-[var(--db-surface-subtle)] text-xs font-medium">
            <tr aria-rowindex={1} className="border-b border-[var(--db-border)]">
              <th scope="col" className="min-w-64 px-3 py-1.5 font-medium">
                {primary?.name ?? t.name}
              </th>
              {shownColumns.map((column) => (
                <th key={column.id} scope="col" className="min-w-32 px-2 py-1.5 font-medium">
                  {column.name}
                </th>
              ))}
              {canMove ? (
                <th scope="col" className="w-10 px-2 py-1.5">
                  <span className="sr-only">{t.treeMove}</span>
                </th>
              ) : null}
            </tr>
          </thead>
          <tbody>
            {lines.map((line, at) => {
              const k = key(line)
              const tabIndex = k === focusKey ? 0 : -1
              const span = 1 + shownColumns.length + (canMove ? 1 : 0)
              if (line.kind !== 'node') {
                return (
                  <tr
                    key={k}
                    aria-rowindex={at + 2}
                    aria-level={line.level}
                    data-row={k}
                    tabIndex={tabIndex}
                    onFocus={() => setFocus(k)}
                    onKeyDown={(event) => onKeyDown(event, line, at)}
                    className="focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-[var(--db-accent)]"
                  >
                    <td
                      colSpan={span}
                      className="py-1.5 text-xs text-[var(--db-text-muted)]"
                      style={{ paddingLeft: `${(line.level - 1) * 1.25 + 2}rem` }}
                    >
                      {line.kind === 'more' ? (
                        <button
                          type="button"
                          tabIndex={-1}
                          className={control}
                          onClick={() => tree.more(line.parent)}
                        >
                          {t.treeShowMore}
                        </button>
                      ) : line.failed ? (
                        <span role="alert">{fill(t.treeLoadFailed, { reason: line.failed })}</span>
                      ) : (
                        t.loading
                      )}
                    </td>
                  </tr>
                )
              }
              const open = Boolean(state.open[line.id])
              const count = state.counts[line.id]
              const branch = state.branches[line.id]
              const leaf = !childrenKnown(line.id)
              const values = state.records[line.id]?.values ?? {}
              return (
                <tr
                  key={k}
                  aria-rowindex={at + 2}
                  aria-level={line.level}
                  aria-posinset={line.index + 1}
                  aria-setsize={line.size}
                  aria-expanded={leaf ? undefined : open}
                  aria-selected={dragged === line.id ? true : undefined}
                  data-row={k}
                  tabIndex={tabIndex}
                  draggable={canMove}
                  onFocus={() => setFocus(k)}
                  onKeyDown={(event) => onKeyDown(event, line, at)}
                  onDragStart={(event) => {
                    event.dataTransfer.effectAllowed = 'move'
                    event.dataTransfer.setData('text/plain', line.id)
                    setDragged(line.id)
                  }}
                  onDragEnd={() => {
                    setDragged(undefined)
                    setOver(undefined)
                  }}
                  onDragOver={(event) => {
                    if (!dragged || dragged === line.id) return
                    event.preventDefault()
                    setOver(line.id)
                  }}
                  onDrop={(event) => drop(event, line.id)}
                  className={`border-b border-[var(--db-border-subtle)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-[var(--db-accent)] ${over === line.id ? 'bg-[var(--db-accent-soft)]' : ''}`}
                >
                  <td
                    className="py-1"
                    style={{ paddingLeft: `${(line.level - 1) * 1.25 + 0.5}rem` }}
                  >
                    <div className="flex min-w-0 items-center gap-1">
                      {leaf ? (
                        <span className="inline-block w-6 shrink-0" />
                      ) : (
                        <button
                          type="button"
                          tabIndex={-1}
                          aria-label={fill(open ? t.treeCollapse : t.treeExpand, {
                            name: labelOf(line.id),
                          })}
                          onClick={() => tree.toggle(line.id)}
                          className="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded hover:bg-[var(--db-surface-muted)]"
                        >
                          {open ? (
                            <ChevronDown size={14} aria-hidden />
                          ) : (
                            <ChevronRight size={14} aria-hidden />
                          )}
                        </button>
                      )}
                      <button
                        type="button"
                        tabIndex={-1}
                        onClick={() => onOpen(line.id)}
                        className="min-w-0 truncate text-left hover:underline"
                      >
                        {labelOf(line.id)}
                      </button>
                      {!open && count && count.n > 0 ? (
                        <span
                          role="img"
                          className="ml-1 shrink-0 rounded-full bg-[var(--db-surface-muted)] px-1.5 text-xs text-[var(--db-text-muted)]"
                          aria-label={fill(count.atLeast ? t.treeBelowAtLeast : t.treeBelow, {
                            count: count.n,
                          })}
                        >
                          {count.n}
                          {count.atLeast ? '+' : ''}
                        </span>
                      ) : null}
                      {open && branch?.status === 'loading' ? (
                        <span className="text-xs text-[var(--db-text-muted)]">{t.loading}</span>
                      ) : null}
                    </div>
                  </td>
                  {shownColumns.map((column) => (
                    <td
                      key={column.id}
                      className="max-w-64 truncate px-2 py-1 text-[var(--db-text-muted)]"
                    >
                      {isEmptyValue(values[column.id]) ? null : (
                        <FieldValue
                          column={column}
                          row={{ id: line.id, values }}
                          users={users}
                          registry={cellRegistry}
                        />
                      )}
                    </td>
                  ))}
                  {canMove ? (
                    <td className="px-2 py-1 text-center">
                      <button
                        type="button"
                        tabIndex={-1}
                        aria-label={fill(t.treeMoveRecord, { name: labelOf(line.id) })}
                        onClick={() => setMoving(line.id)}
                        className="inline-flex h-6 w-6 items-center justify-center rounded text-[var(--db-text-muted)] hover:bg-[var(--db-surface-muted)]"
                      >
                        <GripVertical size={14} aria-hidden />
                      </button>
                    </td>
                  ) : null}
                </tr>
              )
            })}
          </tbody>
        </table>
        {roots && roots.status === 'ready' && roots.ids.length === 0 ? (
          <p className="p-6 text-sm text-[var(--db-text-muted)]">{t.treeEmpty}</p>
        ) : null}
      </div>
      <Modal
        open={moving !== undefined}
        onClose={() => setMoving(undefined)}
        title={moving ? fill(t.treeMoveTitle, { name: labelOf(moving) }) : t.treeMove}
        closeLabel={t.close}
      >
        {moving ? (
          <div className="space-y-3">
            <p className="text-xs text-[var(--db-text-muted)]">{t.treeMoveHint}</p>
            <RecordFinder
              tableId={tableId}
              primaryId={primary?.id}
              label={t.treeNewParent}
              exclude={new Set([moving])}
              onPick={(record) => {
                const id = moving
                setMoving(undefined)
                void move(id, record.id)
              }}
            />
            <button
              type="button"
              className={control}
              onClick={() => {
                const id = moving
                setMoving(undefined)
                void move(id, null)
              }}
            >
              {t.treeMakeTopLevel}
            </button>
          </div>
        ) : null}
      </Modal>
    </section>
  )
}

export default TreeView
