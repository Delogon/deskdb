const uuidPattern = /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i

export interface ViewSearch {
  record?: string
  /** A comment of the open record, as a notification links to it. */
  comment?: string
  scroll?: string
  selection?: string
}

export interface ScrollPosition {
  left: number
  top: number
}

export function parseScroll(value: unknown): ScrollPosition | undefined {
  if (typeof value !== 'string' || !/^\d{1,9}:\d{1,9}$/.test(value)) return
  const [left, top] = value.split(':').map(Number)
  if (left !== undefined && top !== undefined) return { left, top }
}

export function scrollParam({ left, top }: ScrollPosition): string {
  return `${Math.max(0, Math.round(left))}:${Math.max(0, Math.round(top))}`
}

export function selectedIDs(selection: string | undefined): string[] {
  return (
    selection
      ?.split(',')
      .filter((id) => uuidPattern.test(id))
      .map((id) => id.toLowerCase()) ?? []
  )
}

export function validateViewSearch(search: Record<string, unknown>): ViewSearch {
  const { record, comment, scroll, selection } = search
  const ids = typeof selection === 'string' ? selectedIDs(selection) : []
  const recordId =
    typeof record === 'string' && uuidPattern.test(record) ? record.toLowerCase() : undefined
  return {
    record: recordId,
    comment:
      recordId && typeof comment === 'string' && uuidPattern.test(comment)
        ? comment.toLowerCase()
        : undefined,
    scroll: parseScroll(scroll) ? String(scroll) : undefined,
    selection: ids.length ? ids.join(',') : undefined,
  }
}

export function viewStateKey(user: string, viewId: string): string {
  return `deskdb:view:${user}:${viewId}`
}

export function readViewState(
  key: string,
  property: 'scroll' | 'selection',
  incoming?: string,
): string | undefined {
  try {
    const saved = sessionStorage.getItem(`${key}:${property}`)
    if (saved) {
      const { source, value } = JSON.parse(saved) as { source?: string; value?: string }
      if (!incoming || incoming === source) return value
    }
  } catch {
    // The addressable state still works when browser storage is unavailable.
  }
  return incoming
}

export function saveViewState(
  key: string,
  property: 'scroll' | 'selection',
  value: string,
  source?: string,
) {
  try {
    sessionStorage.setItem(`${key}:${property}`, JSON.stringify({ source, value }))
  } catch {
    // Browser storage can be disabled or full.
  }
}
