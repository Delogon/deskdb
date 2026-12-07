import { unwrap } from './api/errors'
import {
  type ExportRequest,
  exportBaseTemplate,
  exportRecords,
  type ImportPreview,
  type ImportResult,
  importRecords,
  previewImport,
} from './api/generated'
import { saveAnswer } from './download'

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

/** The form fields of an upload, without the ones left empty. */
function formFields<T extends Record<string, string | File | undefined>>(fields: T): T {
  return Object.fromEntries(
    Object.entries(fields).filter(([, value]) => value !== undefined && value !== ''),
  ) as T
}

export function requestImportPreview(tableId: string, p: ImportPayload): Promise<ImportPreview> {
  return unwrap(
    previewImport({
      path: { tableId },
      body: formFields({
        file: p.file,
        text: p.text,
        delimiter: p.delimiter,
        locale: p.locale,
        dateOrder: p.dateOrder,
        sheet: p.sheet,
        hasHeader: p.hasHeader === undefined ? undefined : String(p.hasHeader),
      }),
    }),
  )
}

export function commitImport(
  tableId: string,
  p: Pick<ImportPayload, 'file' | 'text'>,
  plan: ImportPlan,
): Promise<ImportResult> {
  return unwrap(
    importRecords({
      path: { tableId },
      body: { ...formFields({ file: p.file, text: p.text }), plan: JSON.stringify(plan) },
    }),
  )
}

export function downloadExport(tableId: string, body: ExportRequest): Promise<void> {
  return saveAnswer(
    exportRecords({ path: { tableId }, body, parseAs: 'blob' }),
    `export.${body.format}`,
  )
}

/**
 * Fetches a base as a template document and stores it as a file. The server
 * names the file; with records the document also holds what the tables hold,
 * as far as a template may carry it.
 */
export function downloadTemplate(baseId: string, includeRecords: boolean): Promise<void> {
  return saveAnswer(
    exportBaseTemplate({
      path: { baseId },
      query: includeRecords ? { includeRecords: true } : undefined,
      parseAs: 'blob',
    }),
    'base.deskdb-template.json',
  )
}
