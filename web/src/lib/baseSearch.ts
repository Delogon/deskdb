// What a search result of a base says, and where it leads.
import type { useNavigate } from '@tanstack/react-router'

import type { SearchResult } from './api/generated'
import type { Messages } from './i18n'

const viewKindMessages = {
  grid: 'viewGrid',
  kanban: 'viewKanban',
  calendar: 'viewCalendar',
  gallery: 'viewGallery',
  form: 'viewForm',
  list: 'viewList',
} as const

function fieldTypeName(t: Messages, type: string | undefined): string {
  if (!type) return ''
  const key = `fieldType${type.charAt(0).toUpperCase()}${type.slice(1)}` as keyof Messages
  return t[key] ?? type
}

/** How a result is shown: its name, and a few words on what it is and where. */
export interface HitDescription {
  label: string
  group: string
}

export function describeHit(hit: SearchResult, t: Messages): HitDescription {
  switch (hit.kind) {
    case 'table':
      return { label: hit.name, group: t.kindTable }
    case 'view': {
      const kind = hit.detail && viewKindMessages[hit.detail as keyof typeof viewKindMessages]
      const parts = [hit.personal ? t.searchPersonalView : t.trashKindView]
      if (kind) parts.push(t[kind])
      parts.push(hit.tableName)
      return { label: hit.name, group: parts.join(' · ') }
    }
    case 'field':
      return {
        label: hit.name,
        group: [t.kindField, fieldTypeName(t, hit.detail), hit.tableName].join(' · '),
      }
    default:
      return {
        label: hit.name || t.viewUntitled,
        group: [t.kindRecord, hit.tableName].join(' · '),
      }
  }
}

type Navigate = ReturnType<typeof useNavigate>

/**
 * Opens a search result where it lives: a table in its first view, a view in
 * its own route, a field in its table, and a record in its table with the
 * record drawer open on it.
 */
export function openHit(navigate: Navigate, baseId: string, hit: SearchResult) {
  switch (hit.kind) {
    case 'view':
      void navigate({
        to: '/bases/$baseId/tables/$tableId/views/$viewId',
        params: { baseId, tableId: hit.tableId, viewId: hit.id },
        search: {},
      })
      break
    case 'record':
      void navigate({
        to: '/bases/$baseId/tables/$tableId',
        params: { baseId, tableId: hit.tableId },
        search: { record: hit.id },
      })
      break
    default:
      void navigate({
        to: '/bases/$baseId/tables/$tableId',
        params: { baseId, tableId: hit.tableId },
      })
  }
}
