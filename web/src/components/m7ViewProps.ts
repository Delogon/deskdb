import type { GridColumn } from '@deskdb/grid'

/**
 * What BasePage hands the M7 view kinds (chart, tree, network). The wave 2
 * contract fixes this shape; M7-D10 and M7-D11 may add props to their own
 * view and pass them in their own branch of BasePage.
 */
export interface M7ViewProps<Config> {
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
