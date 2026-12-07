import type { GridColumn, GridUser } from '@deskdb/grid'
import {
  Accessibility,
  Columns3,
  Download,
  Keyboard,
  Plus,
  Redo2,
  Undo2,
  Upload,
} from 'lucide-react'
import { GridOrganizeToolbar } from '../../components/GridOrganizeToolbar'
import { ViewSwitcher } from '../../components/ViewSwitcher'
import { useA11y } from '../../lib/a11y'
import type { Field, Filter, Sort } from '../../lib/api/generated'
import type { View } from '../../lib/api/queries'
import { useI18n } from '../../lib/i18n'
import type { RowHeight, ViewConfig } from '../../lib/viewConfig'
import type { useViewActions } from './useViewActions'
import type { viewRegistry } from './viewRegistry'

const outlineButton =
  'inline-flex min-h-8 items-center gap-1.5 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1.5 text-xs font-medium text-[var(--db-text)] transition-colors hover:bg-[var(--db-surface-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
const iconButton =
  'inline-flex size-8 items-center justify-center rounded-md text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
const selectLabel =
  'flex items-center gap-1.5 rounded-lg border border-[var(--db-border)] px-2.5 text-xs text-[var(--db-text-muted)]'
const selectControl =
  'min-h-8 font-medium text-[var(--db-text)] outline-[var(--db-accent)] disabled:opacity-60'

/** The grid's layout: row height and how many leading columns stay put. */
function GridLayoutControls({
  disabled,
  rowHeight,
  frozenCount,
  columns,
  onChange,
}: {
  disabled: boolean
  rowHeight: RowHeight
  frozenCount: number
  columns: readonly GridColumn[]
  onChange: (change: { frozen: number } | { rowHeight: RowHeight }) => void
}) {
  const { t } = useI18n()
  return (
    <>
      <label className={selectLabel}>
        <span>{t.gridRowHeight}</span>
        <select
          className={selectControl}
          disabled={disabled}
          value={rowHeight}
          onChange={(e) => onChange({ rowHeight: e.target.value as RowHeight })}
        >
          <option value="short">{t.gridRowHeightShort}</option>
          <option value="medium">{t.gridRowHeightMedium}</option>
          <option value="tall">{t.gridRowHeightTall}</option>
          <option value="extraTall">{t.gridRowHeightExtraTall}</option>
        </select>
      </label>
      <label className={selectLabel}>
        <span>{t.gridFrozenColumns}</span>
        <select
          className={selectControl}
          disabled={disabled}
          value={frozenCount}
          onChange={(e) => onChange({ frozen: Number(e.target.value) })}
        >
          <option value={0}>0</option>
          {columns.map(({ id }, index) => (
            <option key={id} value={index + 1}>
              {index + 1}
            </option>
          ))}
        </select>
      </label>
    </>
  )
}

/** The grid's keyboard help and screen reader mode. */
function GridAccessibilityControls({ onKeyboardHelp }: { onKeyboardHelp: () => void }) {
  const { t } = useI18n()
  const { screenReaderMode, setScreenReaderMode } = useA11y()
  return (
    <>
      <button
        type="button"
        aria-label={t.a11yKeyboardHelp}
        title={t.a11yKeyboardHelp}
        aria-keyshortcuts="F1 Control+/"
        onClick={onKeyboardHelp}
        className={iconButton}
      >
        <Keyboard aria-hidden="true" size={16} />
      </button>
      <button
        type="button"
        aria-pressed={screenReaderMode}
        aria-label={t.a11yScreenReaderMode}
        title={t.a11yScreenReaderMode}
        onClick={() => setScreenReaderMode(!screenReaderMode)}
        className={`inline-flex size-8 items-center justify-center rounded-md hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] ${
          screenReaderMode
            ? 'bg-[var(--db-accent-soft)] text-[var(--db-accent)]'
            : 'text-[var(--db-text-muted)]'
        }`}
      >
        <Accessibility aria-hidden="true" size={16} />
      </button>
    </>
  )
}

/** The bar above the records: view switcher, add, layout, organise, import, export, undo. */
export function ViewToolbar({
  tableId,
  tableLoaded,
  view,
  views,
  kind,
  viewActions,
  permissions,
  config,
  save,
  fields,
  columns,
  groups,
  sorts,
  filter,
  search,
  onSearch,
  rowHeight,
  frozenCount,
  collapse,
  findRequest,
  users,
  history,
  viewSaving,
  saving,
  onAddRecord,
  onAddField,
  onTransfer,
  onKeyboardHelp,
}: {
  tableId: string | undefined
  tableLoaded: boolean
  view: View | undefined
  views: readonly View[]
  kind: (typeof viewRegistry)[View['kind']] | undefined
  viewActions: ReturnType<typeof useViewActions>
  permissions: {
    canWrite: boolean
    canEditSchema: boolean
    canEditViews: boolean
    canShare: boolean
    canImport: boolean
  }
  config: ViewConfig
  save: (edit: (config: ViewConfig) => ViewConfig) => Promise<void> | undefined
  fields: readonly Field[]
  /** The columns the view shows. */
  columns: readonly GridColumn[]
  groups: Sort[]
  sorts: Sort[]
  filter: Filter | undefined
  search: string
  onSearch: (search: string) => void
  rowHeight: RowHeight
  frozenCount: number
  collapse: { onAll: () => void; onNone: () => void }
  findRequest: number
  users: readonly GridUser[] | undefined
  history: {
    canUndo: boolean
    canRedo: boolean
    saving: boolean
    creating: boolean
    move: (redo: boolean) => void
  }
  /** The view's own settings are being written. */
  viewSaving: boolean
  /** Anything is being written. */
  saving: boolean
  onAddRecord: () => void
  onAddField: () => void
  onTransfer: (mode: 'import' | 'export') => void
  onKeyboardHelp: () => void
}) {
  const { t } = useI18n()
  const { canWrite, canEditSchema } = permissions
  const loadsRecords = kind?.loadsRecords ?? true
  const onHistory = (redo: boolean) => () => history.move(redo)
  return (
    <div className="flex min-h-11 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-[var(--db-border)] bg-[var(--db-surface)] px-3 py-1.5">
      <div className="flex flex-wrap items-center gap-2">
        <ViewSwitcher
          key={tableId}
          selected={view}
          views={views}
          pending={!tableId || !tableLoaded || viewActions.pending}
          onSelect={viewActions.open}
          onCreate={viewActions.create}
          onRename={viewActions.rename}
          onDuplicate={viewActions.duplicate}
          onMove={viewActions.move}
          onTrash={viewActions.trash}
          onLock={viewActions.lock}
          onShare={viewActions.share}
          onPublishLink={viewActions.publishLink}
          onRevokeLink={viewActions.revokeLink}
          canEditShared={permissions.canEditViews}
          canShare={permissions.canShare}
        />

        <div aria-hidden="true" className="h-4 w-px bg-[var(--db-border-subtle)]" />

        {loadsRecords && canWrite ? (
          <button
            type="button"
            data-toolbar-add-record="true"
            onClick={onAddRecord}
            disabled={!tableId || history.creating}
            className="inline-flex min-h-8 items-center gap-1.5 rounded-lg bg-[var(--db-accent)] px-3 py-1.5 text-xs font-medium text-[var(--db-accent-text)] shadow-2xs transition hover:bg-[var(--db-accent-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            <Plus aria-hidden="true" className="h-3.5 w-3.5" />
            <span>{t.addRecord}</span>
            <kbd className="ml-0.5 hidden rounded bg-white/20 px-1 py-0.5 font-sans text-[10px] leading-none sm:inline">
              ⇧↵
            </kbd>
          </button>
        ) : null}

        {canEditSchema ? (
          <button type="button" onClick={onAddField} disabled={!tableId} className={outlineButton}>
            <Columns3 aria-hidden="true" className="h-3.5 w-3.5 text-[var(--db-text-muted)]" />
            <span>{t.addField}</span>
          </button>
        ) : null}

        {kind?.gridToolbar ? (
          <GridLayoutControls
            disabled={!view || view.locked || viewSaving}
            rowHeight={rowHeight}
            frozenCount={frozenCount}
            columns={columns}
            onChange={(change) =>
              save((current) =>
                'frozen' in change
                  ? { ...current, columns: { ...current.columns, frozen: change.frozen } }
                  : { ...current, rowHeight: change.rowHeight },
              )
            }
          />
        ) : null}

        {view && loadsRecords ? (
          <GridOrganizeToolbar
            key={view.id}
            locked={view.locked}
            showGrouping={kind?.grouping ?? false}
            fields={fields}
            hidden={config.columns?.hidden ?? []}
            sorts={sorts}
            groups={groups}
            colorByFieldId={config.colorByFieldId}
            colorRules={config.colorRules ?? []}
            onColorByChange={(fieldId) => save((c) => ({ ...c, colorByFieldId: fieldId }))}
            onColorRulesChange={(edit) =>
              save((c) => ({ ...c, colorRules: edit(c.colorRules ?? []) }))
            }
            onGroupsChange={(edit) => save((c) => ({ ...c, groups: edit(c.groups ?? []) }))}
            onCollapseAll={collapse.onAll}
            onExpandAll={collapse.onNone}
            filter={filter}
            aiTableId={tableId}
            search={search}
            findRequest={findRequest}
            users={users}
            onHiddenChange={(edit) =>
              save((c) => ({
                ...c,
                columns: { ...c.columns, hidden: edit(c.columns?.hidden ?? []) },
              }))
            }
            onSortsChange={(edit) => save((c) => ({ ...c, sorts: edit(c.sorts ?? []) }))}
            onFilterChange={(next) => save((c) => ({ ...c, filter: next }))}
            onSearchChange={onSearch}
          />
        ) : null}
      </div>

      <div className="flex items-center gap-2">
        {permissions.canImport ? (
          <button
            type="button"
            disabled={!tableId}
            onClick={() => onTransfer('import')}
            className={outlineButton}
          >
            <Upload aria-hidden="true" className="h-3.5 w-3.5 text-[var(--db-text-muted)]" />
            <span>{t.importAction}</span>
          </button>
        ) : null}
        {loadsRecords ? (
          <button
            type="button"
            disabled={!tableId}
            onClick={() => onTransfer('export')}
            className={outlineButton}
          >
            <Download aria-hidden="true" className="h-3.5 w-3.5 text-[var(--db-text-muted)]" />
            <span>{t.exportAction}</span>
          </button>
        ) : null}
        <button
          type="button"
          aria-label={t.gridUndo}
          title={t.gridUndo}
          aria-keyshortcuts="Control+Z Meta+Z"
          onClick={onHistory(false)}
          disabled={!history.canUndo || history.saving}
          className={`${iconButton} disabled:opacity-40`}
        >
          <Undo2 aria-hidden="true" size={16} />
        </button>
        <button
          type="button"
          aria-label={t.gridRedo}
          title={t.gridRedo}
          aria-keyshortcuts="Control+Shift+Z Meta+Shift+Z"
          onClick={onHistory(true)}
          disabled={!history.canRedo || history.saving}
          className={`${iconButton} disabled:opacity-40`}
        >
          <Redo2 aria-hidden="true" size={16} />
        </button>
        {kind?.gridToolbar ? <GridAccessibilityControls onKeyboardHelp={onKeyboardHelp} /> : null}
        {saving ? (
          <span className="text-xs text-[var(--db-text-muted)]" aria-live="polite">
            {t.saving}
          </span>
        ) : null}
      </div>
    </div>
  )
}
