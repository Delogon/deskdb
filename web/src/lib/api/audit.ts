// The workspace audit log: pages of events, and the CSV export.
import { useInfiniteQuery, useMutation } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  type AuditEvent,
  type AuditEventPage,
  listAuditEvents,
  type Verification,
  verifyAuditLog,
} from './generated'

export type { AuditEvent, AuditEventPage, Verification }

/** What the audit view filters by. Empty values match everything. */
export interface AuditFilter {
  /** A user id. */
  actor?: string
  /** One action, or a group ending in a dot, such as "field.". */
  action?: string
  /** The id of an API token: only what was done with it. */
  token?: string
  /** Only what was done with an API token (api_token) or through MCP (mcp). */
  via?: 'api_token' | 'mcp'
  /** A day (YYYY-MM-DD), inclusive, in the viewer's time zone. */
  fromDay?: string
  /** A day (YYYY-MM-DD), inclusive, in the viewer's time zone. */
  toDay?: string
}

/** The groups of actions a workspace log holds, for the action filter. */
export const auditGroups = [
  'workspace.',
  'member.',
  'base.',
  'table.',
  'field.',
  'view.',
  'share_link.',
  'form.',
  'records.',
  'trash.',
  'audit.',
] as const

/** The filter as the API's query: whole days become a time range. */
export function auditQuery(f: AuditFilter): Record<string, string> {
  const q: Record<string, string> = {}
  if (f.actor) q.actor = f.actor
  if (f.action) q.action = f.action
  if (f.token) q.token = f.token.trim()
  if (f.via) q.via = f.via
  if (f.fromDay) q.from = startOfDay(f.fromDay).toISOString()
  if (f.toDay) {
    const end = startOfDay(f.toDay)
    end.setDate(end.getDate() + 1)
    q.to = end.toISOString()
  }
  return q
}

function startOfDay(day: string): Date {
  const [y, m, d] = day.split('-').map(Number)
  return new Date(y ?? 1970, (m ?? 1) - 1, d ?? 1)
}

/** The workspace's audit events under the filter, newest first, a page at a time. */
export function useAuditEvents(
  workspaceId: string | undefined,
  filter: AuditFilter,
  enabled: boolean,
) {
  const query = auditQuery(filter)
  return useInfiniteQuery({
    queryKey: ['audit', workspaceId ?? '', query],
    queryFn: ({ pageParam }) =>
      unwrap(
        listAuditEvents({
          path: { workspaceId: workspaceId ?? '' },
          query: { ...query, cursor: pageParam || undefined },
        }),
      ),
    initialPageParam: '',
    getNextPageParam: (last) => last.nextCursor || undefined,
    enabled: Boolean(workspaceId) && enabled,
  })
}

/** Downloads the filtered events as CSV. The server records the export. */
export async function downloadAuditCSV(workspaceId: string, filter: AuditFilter): Promise<void> {
  const params = new URLSearchParams(auditQuery(filter))
  const query = params.toString() ? `?${params}` : ''
  const res = await fetch(
    `/api/v1/workspaces/${encodeURIComponent(workspaceId)}/audit/export${query}`,
    { credentials: 'same-origin' },
  )
  if (!res.ok) {
    let msg = res.statusText || 'Export failed'
    try {
      const p = (await res.json()) as { detail?: string; title?: string }
      msg = p.detail || p.title || msg
    } catch {
      // not a problem document
    }
    throw new Error(msg)
  }
  const cd = res.headers.get('Content-Disposition') ?? ''
  const name = /filename="?([^";]+)"?/i.exec(cd)?.[1] || 'audit.csv'
  const url = URL.createObjectURL(await res.blob())
  const a = document.createElement('a')
  a.href = url
  a.download = name
  document.body.appendChild(a)
  a.click()
  a.remove()
  URL.revokeObjectURL(url)
}

/** Runs the check of the audit log's hash chain (M5-S13). */
export function useVerifyAuditLog(workspaceId: string | undefined) {
  return useMutation({
    mutationFn: () => unwrap(verifyAuditLog({ path: { workspaceId: workspaceId ?? '' } })),
  })
}
