// biome-ignore-all lint/a11y/noRedundantRoles: the table elements are restyled with display block and absolute positioning for virtualisation, which drops their implicit table roles in some browsers, so the ARIA grid roles are explicit
// biome-ignore-all lint/a11y/noNoninteractiveElementToInteractiveRole: a table element carries the ARIA grid pattern (role grid and gridcell are allowed on table and td)
// biome-ignore-all lint/a11y/useFocusableInteractive: the grid cells are focusable through a roving tabindex that is set per cell, not as a literal
import type { VirtualItem } from '@tanstack/react-virtual'
import { formatClipboardCell } from './clipboard.ts'
import type { GridBodyEnv } from './gridBodyEnv.ts'
import { colorWash, GUTTER_WIDTH } from './gridMetrics.ts'
import { includesCell } from './range.ts'
import type { GridRow } from './types.ts'

interface GridCellProps {
  env: GridBodyEnv
  row: GridRow
  rowIndex: number
  vCol: VirtualItem
  isSelected: boolean
}

/** One cell of a record row: its state, the editor or the rendered value, and the fill handle. */
export function GridCell({ env, row, rowIndex, vCol, isSelected }: GridCellProps) {
  const {
    columns,
    pinnedCount,
    cellRegistry,
    focused,
    editing,
    selectedRange,
    filling,
    onCommitCells,
    onCommitCell,
    searchWord,
    users,
    cellErrors,
    gridRange,
    setFocused,
    setGridSelection,
    startEditing,
    onUploadFiles,
    handleCellKeyDown,
    labels,
    onCreateSelectOption,
    searchLinkRecords,
    createLinkRecord,
    commitEdit,
    focusCell,
    setEditing,
    rowHeight,
    onExpandRecord,
  } = env
  const col = columns[vCol.index]
  if (!col) return null
  const pinned = vCol.index < pinnedCount
  const plugin = cellRegistry[col.type] ?? cellRegistry.text
  const isFocused = focused?.rowIndex === rowIndex && focused?.colIndex === vCol.index
  const isEditing = editing?.rowIndex === rowIndex && editing?.colIndex === vCol.index
  const isTabStop = isFocused || (focused === null && rowIndex === 0 && vCol.index === 0)
  const inRange = Boolean(selectedRange && includesCell(selectedRange, rowIndex, vCol.index))
  const inFill = Boolean(filling && includesCell(filling, rowIndex, vCol.index))
  const showFillHandle =
    (onCommitCells || onCommitCell) &&
    !editing &&
    selectedRange &&
    rowIndex === selectedRange.bottom &&
    vCol.index === selectedRange.right
  const searchMatch = Boolean(
    searchWord &&
      formatClipboardCell(row.values[col.id], col, users).toLowerCase().includes(searchWord),
  )
  const cellError = cellErrors?.get(`${row.id}:${col.id}`)
  const cellValue = cellError ? cellError.value : row.values[col.id]
  const evaluationError = row.evaluationErrors?.[col.id]
  const recoveryId = cellError ? `save-${row.id}-${col.id}` : undefined
  const color = row.cellColors?.[col.id]
  const backgroundColor =
    isEditing || isSelected || inRange || cellError
      ? undefined
      : colorWash(color ?? (pinned ? row.rowColor : undefined))

  return (
    <td
      key={col.id}
      role="gridcell"
      aria-colindex={vCol.index + 2}
      aria-readonly={col.readOnly || undefined}
      aria-invalid={cellError || evaluationError ? true : undefined}
      aria-describedby={recoveryId}
      data-readonly={col.readOnly || undefined}
      data-grid-pinned={pinned || undefined}
      data-focused={isFocused || undefined}
      data-grid-range={inRange || undefined}
      data-grid-fill-preview={inFill || undefined}
      data-grid-search-match={searchMatch || undefined}
      data-grid-cell-color={color}
      data-editing={isEditing || undefined}
      data-error={cellError ? 'true' : undefined}
      tabIndex={isTabStop ? 0 : -1}
      data-grid-cell={`${rowIndex}:${vCol.index}`}
      onPointerDown={(event) => {
        if (event.target instanceof Element && event.target.closest('[data-grid-save-recovery]'))
          return
        gridRange.selectByPointer(event, {
          rowIndex: rowIndex,
          colIndex: vCol.index,
        })
      }}
      onClick={(event) => {
        if (isEditing || event.detail !== 0) return
        const cell = { rowIndex: rowIndex, colIndex: vCol.index }
        setFocused(cell)
        setGridSelection({ anchor: cell, end: cell })
      }}
      onDoubleClick={(event) => {
        if (event.target instanceof Element && event.target.closest('[data-grid-save-recovery]'))
          return
        startEditing(rowIndex, vCol.index)
      }}
      onDragOver={
        col.type === 'attachment' && onUploadFiles
          ? (event) => {
              if (event.dataTransfer.types.includes('Files')) event.preventDefault()
            }
          : undefined
      }
      onDrop={
        col.type === 'attachment' && onUploadFiles
          ? (event) => {
              if (!event.dataTransfer.files.length) return
              event.preventDefault()
              onUploadFiles(row.id, col.id, Array.from(event.dataTransfer.files))
            }
          : undefined
      }
      onKeyDown={(e) => handleCellKeyDown(e, rowIndex, vCol.index)}
      style={{
        left: GUTTER_WIDTH + vCol.start,
        width: vCol.size,
        backgroundColor,
      }}
      className={`db-grid-cell group/cell flex h-full items-center border-r border-[var(--db-border-subtle)] p-0 outline-none ${pinned ? `sticky shrink-0 ${isEditing || cellError ? 'z-40' : 'z-30'} ${isSelected ? 'bg-[var(--db-accent-soft)]' : 'bg-[var(--db-surface)] group-hover/row:bg-[var(--db-surface-hover)]'}` : 'absolute top-0'} ${
        isEditing
          ? `${pinned ? '' : 'z-30'} bg-[var(--db-surface)] shadow-xs ring-2 ring-inset ring-[var(--db-accent)]`
          : cellError
            ? `${pinned ? '' : 'z-20 bg-[var(--db-danger-soft)]/40'} ring-2 ring-inset ring-[var(--db-danger)]`
            : isFocused
              ? `${pinned ? '' : 'z-10'} ring-2 ring-inset ring-[var(--db-accent)]`
              : ''
      } ${searchMatch && !isEditing ? 'ring-2 ring-inset ring-[var(--db-warning)]' : ''} ${inFill ? 'outline-dashed outline-1 -outline-offset-1 outline-[var(--db-accent)]' : ''} ${inRange && !isEditing && !isFocused ? 'bg-[var(--db-accent-soft)]' : ''} ${plugin?.align === 'center' ? 'justify-center' : ''}`}
    >
      {cellError && !isEditing ? (
        <div
          data-grid-save-recovery
          className="invisible absolute top-full left-0 z-50 w-max max-w-64 rounded-md border border-[var(--db-danger)]/40 bg-[var(--db-surface-elevated)] px-2.5 py-2 text-xs text-[var(--db-danger)] shadow-md group-focus-within/cell:visible group-hover/cell:visible"
        >
          <span id={recoveryId}>{cellError.message}</span>
          <div className="mt-1.5 flex items-center gap-2">
            <button
              type="button"
              className="rounded border border-[var(--db-danger)]/40 px-1.5 py-0.5 font-medium focus-visible:outline-2 focus-visible:outline-[var(--db-danger)]"
              onClick={cellError.retry}
            >
              {labels.retrySave}
            </button>
            <button
              type="button"
              className="underline focus-visible:outline-2 focus-visible:outline-[var(--db-danger)]"
              onClick={cellError.revert}
            >
              {labels.revertSave}
            </button>
          </div>
        </div>
      ) : null}
      {isEditing && plugin?.editor ? (
        plugin.editor({
          value: cellValue,
          initialInput: editing.initialInput,
          column: col,
          row,
          users,
          onCreateSelectOption,
          selectEditorLabels: labels.select,
          searchLinkRecords,
          createLinkRecord,
          linkEditorLabels: labels.link,
          commit: (val, move) => commitEdit(rowIndex, vCol.index, val, move),
          cancel: () => {
            setEditing(null)
            focusCell(rowIndex, vCol.index)
          },
        })
      ) : (
        <div className="flex h-full w-full items-center overflow-hidden px-2.5">
          {evaluationError ? (
            <span className="truncate text-[var(--db-danger)]" title={evaluationError.message}>
              {evaluationError.message}
            </span>
          ) : (
            plugin?.render({
              value: cellValue,
              column: col,
              row,
              focused: isFocused,
              editing: isEditing,
              wrapText: rowHeight > 36,
              users,
              commit: (val) => onCommitCell?.(row.id, col.id, val),
              openRecord: onExpandRecord ? () => onExpandRecord(row.id) : undefined,
            })
          )}
        </div>
      )}
      {showFillHandle ? (
        <span
          aria-hidden="true"
          data-grid-fill-handle
          onPointerDown={gridRange.startFill}
          className="absolute right-0 bottom-0 z-10 h-3 w-3 cursor-crosshair touch-none bg-[var(--db-accent)] ring-1 ring-[var(--db-surface)]"
        />
      ) : null}
    </td>
  )
}
