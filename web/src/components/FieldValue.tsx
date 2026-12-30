import {
  type CellRegistry,
  defaultCellRegistry,
  formatClipboardCell,
  type GridColumn,
  type GridRow,
  type GridUser,
} from '@deskdb/grid'

/** True when a field has nothing to show, so a card can leave it out. */
export function isEmptyValue(value: unknown): boolean {
  if (value === null || value === undefined) return true
  if (typeof value === 'string') return value.trim() === ''
  if (Array.isArray(value)) return value.length === 0
  if (typeof value === 'object') return Object.keys(value).length === 0
  return false
}

const noCommit = () => {}

interface FieldValueProps {
  column: GridColumn
  row: GridRow
  users?: readonly GridUser[]
  /** The cell plugins; the grid's defaults when absent. */
  registry?: CellRegistry
  /** Long text keeps its line breaks and wraps, instead of ending in one line. */
  wrapText?: boolean
}

/**
 * One field value, shown read-only with the cell plugin the grid uses. Interactive controls are inert
 * and nothing is ever committed, so a click on a card cannot change data.
 */
export function FieldValue({
  column,
  row,
  users,
  registry = defaultCellRegistry,
  wrapText,
}: FieldValueProps) {
  const value = row.values[column.id]
  const plugin = registry[column.type]
  const text = formatClipboardCell(value, column, users)
  if (!plugin) return <span className="block min-w-0 truncate">{text}</span>
  const interactive = column.type === 'rating' || column.type === 'checkbox'
  const rendered = plugin.render({
    value,
    column: { ...column, readOnly: true },
    row,
    focused: false,
    editing: false,
    wrapText,
    users,
    commit: noCommit,
  })
  if (!interactive) {
    return <span className="block min-w-0 max-w-full overflow-hidden">{rendered}</span>
  }
  // inert hides its subtree from assistive technology too, so the text value sits beside it.
  return (
    <span className="block min-w-0 max-w-full overflow-hidden">
      <span inert aria-hidden="true">
        {rendered}
      </span>
      <span className="sr-only">{text}</span>
    </span>
  )
}
