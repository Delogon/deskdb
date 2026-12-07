import type { GridColumn } from '@deskdb/grid'

/**
 * What BasePage hands the chart, tree and network views. Each view's own props
 * extend this shape.
 */
export interface ViewKindProps<Config> {
  name: string
  tableId: string
  viewId: string
  /** The fields the caller may see, in the view's order. */
  fields: GridColumn[]
  config: Config | undefined
  locked: boolean
  onConfigChange: (config: Config) => void
  onOpen: (recordId: string) => void
}
