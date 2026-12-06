import { lazy } from 'react'
import { CalendarView } from './CalendarView'
import { FormView } from './FormView'
import { KanbanView } from './KanbanView'
import { GalleryView, ListView } from './RecordCollectionViews'

export const viewRegistry = {
  calendar: CalendarView,
  kanban: KanbanView,
  gallery: GalleryView,
  list: ListView,
  form: FormView,
  // M7 view kinds load as their own chunks (M7-D10, M7-D11).
  chart: lazy(() => import('./ChartView')),
  tree: lazy(() => import('./TreeView')),
  network: lazy(() => import('./NetworkView')),
} as const
