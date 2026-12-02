import { CalendarView } from './CalendarView'
import { KanbanView } from './KanbanView'
import { GalleryView, ListView } from './RecordCollectionViews'

export const viewRegistry = {
  calendar: CalendarView,
  kanban: KanbanView,
  gallery: GalleryView,
  list: ListView,
} as const
