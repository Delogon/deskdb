import type { GridUser } from '@deskdb/grid'
import {
  ArrowDown,
  ArrowUp,
  ArrowUpDown,
  EyeOff,
  GripVertical,
  Layers3,
  ListFilter,
  Palette,
  Search,
  X,
} from 'lucide-react'
import { lazy, Suspense, useEffect, useLayoutEffect, useRef, useState } from 'react'
import type { Field, Filter, GridColorRule, Sort } from '../lib/api/generated'
import { useI18n } from '../lib/i18n'

// Loaded when their panel opens, because the first load of a base has a budget.
const GridFilters = lazy(() => import('./GridFilters').then((m) => ({ default: m.GridFilters })))
const GridColorControls = lazy(() =>
  import('./GridColorControls').then((m) => ({ default: m.GridColorControls })),
)

type OrderEdit = (current: readonly Sort[]) => Sort[]

interface GridOrganizeToolbarProps {
  locked?: boolean
  showGrouping?: boolean
  fields: readonly Field[]
  hidden: readonly string[]
  sorts: readonly Sort[]
  groups: readonly Sort[]
  colorByFieldId?: string
  colorRules: readonly GridColorRule[]
  onColorByChange: (fieldId: string | undefined) => void
  onColorRulesChange: (edit: (rules: readonly GridColorRule[]) => GridColorRule[]) => void
  onGroupsChange: (edit: OrderEdit) => void
  onCollapseAll: () => void
  onExpandAll: () => void
  filter?: Filter
  /** The table, for "Describe what you want to see". */
  aiTableId?: string
  search: string
  findRequest: number
  users?: readonly GridUser[]
  onHiddenChange: (edit: (current: readonly string[]) => string[]) => void
  onSortsChange: (edit: OrderEdit) => void
  onFilterChange: (filter: Filter | undefined) => void
  onSearchChange: (search: string) => void
}

const trigger =
  'inline-flex min-h-8 flex-none items-center gap-1.5 whitespace-nowrap rounded-lg border max-sm:min-h-11 border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1.5 text-xs font-medium text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] aria-expanded:bg-[var(--db-accent-soft)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-50'
const control =
  'min-w-0 rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1.5 text-xs focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
const action =
  'rounded px-1.5 py-1 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'

export function GridOrganizeToolbar({
  locked = false,
  showGrouping = true,
  fields,
  hidden,
  sorts,
  groups,
  colorByFieldId,
  colorRules,
  onColorByChange,
  onColorRulesChange,
  onGroupsChange,
  onCollapseAll,
  onExpandAll,
  filter,
  aiTableId,
  search,
  findRequest,
  users,
  onHiddenChange,
  onSortsChange,
  onFilterChange,
  onSearchChange,
}: GridOrganizeToolbarProps) {
  const { t } = useI18n()
  const region = useRef<HTMLDivElement>(null)
  const searchInput = useRef<HTMLInputElement>(null)
  const opener = useRef<HTMLButtonElement>(null)
  const [anchor, setAnchor] = useState({ top: 0, left: 0 })
  const focusSearchOnOpen = useRef(false)
  const [panel, setPanel] = useState<'filters' | 'sort' | 'fields' | 'groups' | 'colors' | null>(
    null,
  )
  const [searchOpen, setSearchOpen] = useState(Boolean(search))
  const [draftSearch, setDraftSearch] = useState(search)
  const [fieldSearch, setFieldSearch] = useState('')
  const oldDrag = useRef<number | null>(null)
  const searchTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const filterTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const queuedFilter = useRef<(() => void) | null>(null)
  const hiddenSet = new Set(hidden)
  const grouping = panel === 'groups'
  const fieldOrder = grouping ? groups : sorts
  const onOrderChange = grouping ? onGroupsChange : onSortsChange
  const addFieldLabel = grouping ? t.gridGroupAdd : t.gridSortAdd
  const candidates = fields.filter(
    (field) => field.sortable && !fieldOrder.some((sort) => sort.fieldId === field.id),
  )
  const displayed = fields.filter((field) =>
    field.name.toLowerCase().includes(fieldSearch.trim().toLowerCase()),
  )

  useEffect(() => {
    if (searchTimer.current === null) setDraftSearch(search)
  }, [search])

  useEffect(() => {
    if (findRequest < 1) return
    if (searchInput.current) {
      searchInput.current.focus()
    } else {
      focusSearchOnOpen.current = true
      setSearchOpen(true)
    }
  }, [findRequest])

  useLayoutEffect(() => {
    if (searchOpen && focusSearchOnOpen.current) {
      searchInput.current?.focus()
      focusSearchOnOpen.current = false
    }
  }, [searchOpen])

  useEffect(() => {
    const outside = (e: PointerEvent) => {
      if (e.target instanceof Node && !region.current?.contains(e.target)) setPanel(null)
    }
    document.addEventListener('pointerdown', outside)
    return () => {
      document.removeEventListener('pointerdown', outside)
      if (searchTimer.current !== null) clearTimeout(searchTimer.current)
      if (filterTimer.current !== null) clearTimeout(filterTimer.current)
      queuedFilter.current?.()
    }
  }, [])

  const searchFor = (value: string) => {
    setDraftSearch(value)
    if (searchTimer.current !== null) clearTimeout(searchTimer.current)
    if (!value.trim()) {
      searchTimer.current = null
      onSearchChange('')
      return
    }
    searchTimer.current = setTimeout(() => {
      searchTimer.current = null
      onSearchChange(value.trim())
    }, 250)
  }

  const queueFilter = (value: Filter | undefined) => {
    if (filterTimer.current !== null) clearTimeout(filterTimer.current)
    queuedFilter.current = () => onFilterChange(value)
    filterTimer.current = setTimeout(() => {
      filterTimer.current = null
      queuedFilter.current?.()
      queuedFilter.current = null
    }, 250)
  }

  const moveSort = (from: number, to: number) => {
    const field = fieldOrder[from]?.fieldId
    const target = fieldOrder[to]?.fieldId
    if (!field || !target || from === to) return
    onOrderChange((current) => {
      const start = current.findIndex((item) => item.fieldId === field)
      const end = current.findIndex((item) => item.fieldId === target)
      if (start < 0 || end < 0) return [...current]
      const next = [...current]
      const [item] = next.splice(start, 1)
      if (item) next.splice(end, 0, item)
      return next
    })
  }

  return (
    <div
      ref={region}
      role="toolbar"
      aria-label={t.gridOrganize}
      className="flex flex-none flex-nowrap items-center gap-2"
      onKeyDown={(e) => {
        if (e.key === 'Escape' && panel) {
          e.stopPropagation()
          setPanel(null)
          opener.current?.focus()
        }
      }}
    >
      {(
        [
          { key: 'filters', label: t.gridFilters, icon: ListFilter, count: filter ? 1 : 0 },
          { key: 'sort', label: t.gridSort, icon: ArrowUpDown, count: sorts.length },
          { key: 'groups', label: t.gridGroup, icon: Layers3, count: groups.length },
          { key: 'fields', label: t.gridHiddenFields, icon: EyeOff, count: hidden.length },
          {
            key: 'colors',
            label: t.gridColor,
            icon: Palette,
            count: colorRules.length + Number(Boolean(colorByFieldId)),
          },
        ] as const
      )
        .filter(({ key }) => showGrouping || key !== 'groups')
        .map(({ key, label, icon: Icon, count }) => (
          <button
            key={key}
            type="button"
            className={trigger}
            disabled={locked}
            title={locked ? t.viewLocked : undefined}
            aria-expanded={!locked && panel === key}
            onClick={(e) => {
              opener.current = e.currentTarget
              // The toolbar scrolls, which would clip a panel inside it.
              const box = e.currentTarget.getBoundingClientRect()
              const width = Math.min(384, window.innerWidth - 32)
              setAnchor({
                top: box.bottom + 4,
                left: Math.max(16, Math.min(box.left, window.innerWidth - width - 16)),
              })
              setPanel(panel === key ? null : key)
            }}
          >
            <Icon size={14} aria-hidden="true" />
            {label}
            {count ? <span className="tabular-nums text-[var(--db-accent)]">{count}</span> : null}
          </button>
        ))}

      {searchOpen || search ? (
        <div className="flex h-8 flex-none items-center gap-1 rounded-lg max-sm:h-11 border border-[var(--db-border)] px-2 focus-within:ring-2 focus-within:ring-[var(--db-accent)]">
          <Search size={14} aria-hidden="true" />
          <input
            ref={searchInput}
            aria-label={t.gridSearch}
            placeholder={t.gridSearch}
            value={draftSearch}
            type="search"
            maxLength={200}
            className="w-36 bg-transparent text-xs outline-none [&::-webkit-search-cancel-button]:hidden"
            onChange={(e) => searchFor(e.target.value)}
          />
          <button
            type="button"
            aria-label={t.gridSearchClose}
            className={action}
            onClick={() => {
              searchFor('')
              setSearchOpen(false)
            }}
          >
            <X size={14} aria-hidden="true" />
          </button>
        </div>
      ) : (
        <button
          type="button"
          className={trigger}
          onClick={() => {
            focusSearchOnOpen.current = true
            setSearchOpen(true)
          }}
        >
          <Search size={14} aria-hidden="true" />
          {t.gridSearch}
        </button>
      )}

      {panel && !locked ? (
        <section
          aria-label={
            panel === 'filters'
              ? t.gridFilters
              : panel === 'sort'
                ? t.gridSort
                : panel === 'groups'
                  ? t.gridGroup
                  : panel === 'colors'
                    ? t.gridColor
                    : t.gridHiddenFields
          }
          style={{ top: anchor.top, left: anchor.left }}
          className="fixed z-[70] max-h-[60vh] w-[min(24rem,calc(100vw-2rem))] overflow-auto rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-elevated)] p-3 shadow-xl"
        >
          {panel === 'filters' ? (
            <Suspense fallback={null}>
              <GridFilters
                fields={fields}
                filter={filter}
                users={users}
                aiTableId={aiTableId}
                startBlank
                onChange={queueFilter}
              />
            </Suspense>
          ) : null}
          {panel === 'sort' || panel === 'groups' ? (
            <div className="space-y-2">
              {fieldOrder.map((sort, index) => {
                const field = fields.find((candidate) => candidate.id === sort.fieldId)
                return (
                  <fieldset
                    key={sort.fieldId}
                    aria-label={field?.name}
                    className="flex items-center gap-1.5"
                    onDragOver={(e) => {
                      if (oldDrag.current !== null) e.preventDefault()
                    }}
                    onDrop={(e) => {
                      const from = oldDrag.current
                      oldDrag.current = null
                      if (from === null) return
                      e.preventDefault()
                      moveSort(from, index)
                    }}
                  >
                    <span
                      aria-hidden="true"
                      draggable
                      onDragEnd={() => {
                        oldDrag.current = null
                      }}
                      onDragStart={(e) => {
                        oldDrag.current = index
                        e.dataTransfer.effectAllowed = 'move'
                        e.dataTransfer.setData('text/plain', '')
                      }}
                      className="cursor-grab"
                    >
                      <GripVertical size={14} />
                    </span>
                    <span className="min-w-0 flex-1 truncate text-sm">{field?.name}</span>
                    <select
                      aria-label={grouping ? t.gridGroupDirection : t.gridSortDirection}
                      className={control}
                      value={sort.direction}
                      onChange={(e) => {
                        const direction = e.target.value
                        onOrderChange((current) =>
                          current.map((item) =>
                            item.fieldId === sort.fieldId ? { ...item, direction } : item,
                          ),
                        )
                      }}
                    >
                      <option value="asc">{t.gridSortAsc}</option>
                      <option value="desc">{t.gridSortDesc}</option>
                    </select>
                    <button
                      type="button"
                      aria-label={t.gridSortMoveUp}
                      disabled={index === 0}
                      className={action}
                      onClick={() => moveSort(index, index - 1)}
                    >
                      <ArrowUp size={14} aria-hidden="true" />
                    </button>
                    <button
                      type="button"
                      aria-label={t.gridSortMoveDown}
                      disabled={index === fieldOrder.length - 1}
                      className={action}
                      onClick={() => moveSort(index, index + 1)}
                    >
                      <ArrowDown size={14} aria-hidden="true" />
                    </button>
                    <button
                      type="button"
                      aria-label={grouping ? t.gridGroupRemove : t.gridSortRemove}
                      className={action}
                      onClick={() =>
                        onOrderChange((current) =>
                          current.filter((item) => item.fieldId !== sort.fieldId),
                        )
                      }
                    >
                      <X size={14} aria-hidden="true" />
                    </button>
                  </fieldset>
                )
              })}
              <select
                aria-label={addFieldLabel}
                className={`${control} w-full`}
                value=""
                disabled={!candidates.length || fieldOrder.length >= (grouping ? 3 : 8)}
                onChange={(e) => {
                  const fieldId = e.target.value
                  if (!fieldId) return
                  onOrderChange((current) =>
                    current.some((item) => item.fieldId === fieldId) ||
                    current.length >= (grouping ? 3 : 8)
                      ? [...current]
                      : [...current, { fieldId, direction: 'asc' }],
                  )
                }}
              >
                <option value="">{addFieldLabel}</option>
                {candidates.map((field) => (
                  <option key={field.id} value={field.id}>
                    {field.name}
                  </option>
                ))}
              </select>
              {grouping && groups.length ? (
                <div className="flex items-center gap-2">
                  <button type="button" className={action} onClick={onCollapseAll}>
                    {t.gridGroupCollapseAll}
                  </button>
                  <button type="button" className={action} onClick={onExpandAll}>
                    {t.gridGroupExpandAll}
                  </button>
                </div>
              ) : null}
            </div>
          ) : null}
          {panel === 'colors' ? (
            <Suspense fallback={null}>
              <GridColorControls
                fields={fields}
                users={users}
                fieldId={colorByFieldId}
                rules={colorRules}
                onFieldChange={onColorByChange}
                onRuleChange={onColorRulesChange}
              />
            </Suspense>
          ) : null}
          {panel === 'fields' ? (
            <div className="space-y-2">
              <div className="flex items-center gap-2">
                <input
                  aria-label={t.gridFindFields}
                  placeholder={t.gridFindFields}
                  className={`${control} flex-1`}
                  type="search"
                  value={fieldSearch}
                  onChange={(e) => setFieldSearch(e.target.value)}
                />
                <button type="button" className={action} onClick={() => onHiddenChange(() => [])}>
                  {t.showAllFields}
                </button>
                <button
                  type="button"
                  className={action}
                  onClick={() => onHiddenChange(() => fields.map((field) => field.id))}
                >
                  {t.gridHideAll}
                </button>
              </div>
              <div className="divide-y divide-[var(--db-border-subtle)]">
                {displayed.map((field) => (
                  <label key={field.id} className="flex items-center gap-2 px-1 py-1.5 text-sm">
                    <input
                      type="checkbox"
                      checked={!hiddenSet.has(field.id)}
                      className="accent-[var(--db-accent)]"
                      onChange={(e) => {
                        const checked = e.target.checked
                        onHiddenChange((current) =>
                          checked
                            ? current.filter((id) => id !== field.id)
                            : [...new Set([...current, field.id])],
                        )
                      }}
                    />
                    {field.name}
                  </label>
                ))}
              </div>
            </div>
          ) : null}
        </section>
      ) : null}
    </div>
  )
}
