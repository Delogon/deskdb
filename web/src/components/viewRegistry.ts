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
} as const
