import type { ExportRequest, ImportPreview, ImportResult } from './api/generated'

export type { ExportRequest, ImportPreview, ImportResult }

export interface ImportColumnMap {
  index: number
  action: 'map' | 'create' | 'skip'
  fieldId?: string
  fieldName?: string
  fieldType?: string
  fieldOptions?: Record<string, unknown>
  personalData?: boolean
}

export interface ImportPlan {
  mode: 'append' | 'replace' | 'upsert'
  matchFieldId?: string
  hasHeader: boolean
  delimiter?: string
  locale?: string
  dateOrder?: string
  sheet?: string
  skipInvalid?: boolean
  columns: ImportColumnMap[]
  /** M7-D17: import into a new time series table made from the file. */
  timeSeries?: { tableName: string; timeColumn: number; seriesColumns?: number[] }
  /** M7-D17: fill a hierarchy from a parent column. */
  hierarchy?: { parentColumn: number; keyColumn: number; fieldName?: string }
}

export interface ImportPayload {
  file?: File
  text?: string
  delimiter?: string
  locale?: string
  dateOrder?: string
  sheet?: string
  hasHeader?: boolean
}

async function readError(response: Response, fallback: string): Promise<Error> {
  let msg = response.statusText || fallback
  try {
    const p = (await response.json()) as { detail?: string; title?: string }
    msg = p.detail || p.title || msg
  } catch {
    // ignore non-JSON errors
  }
  return new Error(msg)
}

async function postForm<T>(
  url: string,
  fields: Record<string, string | File | undefined>,
): Promise<T> {
  const form = new FormData()
  for (const [k, v] of Object.entries(fields)) {
    if (v !== undefined && v !== '') form.append(k, v)
  }
  const res = await fetch(url, { method: 'POST', credentials: 'same-origin', body: form })
  if (!res.ok) throw await readError(res, 'Request failed')
  return (await res.json()) as T
}

export function requestImportPreview(tableId: string, p: ImportPayload): Promise<ImportPreview> {
  return postForm(`/api/v1/tables/${encodeURIComponent(tableId)}/import/preview`, {
    file: p.file,
    text: p.text,
    delimiter: p.delimiter,
    locale: p.locale,
    dateOrder: p.dateOrder,
    sheet: p.sheet,
    hasHeader: p.hasHeader === undefined ? undefined : String(p.hasHeader),
  })
}

export function commitImport(
  tableId: string,
  p: Pick<ImportPayload, 'file' | 'text'>,
  plan: ImportPlan,
): Promise<ImportResult> {
  return postForm(`/api/v1/tables/${encodeURIComponent(tableId)}/import`, {
    file: p.file,
    text: p.text,
    plan: JSON.stringify(plan),
  })
}

export async function downloadExport(tableId: string, body: ExportRequest): Promise<void> {
  const res = await fetch(`/api/v1/tables/${encodeURIComponent(tableId)}/export`, {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
  if (!res.ok) throw await readError(res, 'Export failed')
  const cd = res.headers.get('Content-Disposition') ?? ''
  const name =
    decodeURIComponent(/filename\*=UTF-8''([^;]+)/i.exec(cd)?.[1] ?? '') ||
    /filename="?([^";]+)"?/i.exec(cd)?.[1] ||
    `export.${body.format}`
  saveAsFile(await res.blob(), name)
}

/**
 * Fetches a base as a template document and stores it as a file. The server
 * names the file; with records the document also holds what the tables hold,
 * as far as a template may carry it.
 */
export async function downloadTemplate(baseId: string, includeRecords: boolean): Promise<void> {
  const query = includeRecords ? '?includeRecords=true' : ''
  const res = await fetch(`/api/v1/bases/${encodeURIComponent(baseId)}/template${query}`, {
    method: 'GET',
    credentials: 'same-origin',
  })
  if (!res.ok) throw await readError(res, 'Export failed')
  const cd = res.headers.get('Content-Disposition') ?? ''
  const name = /filename="?([^";]+)"?/i.exec(cd)?.[1] || 'base.deskdb-template.json'
  saveAsFile(await res.blob(), name)
}

function saveAsFile(blob: Blob, name: string) {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}
