import type { Template } from './api/generated'

export type { Template }

/** The version of the template document this app reads. */
export const TEMPLATE_VERSION = 1

/**
 * Reads a template document from the text of a file, and returns undefined
 * when it is not one this app can read: not JSON, not an object, of another
 * version, or without a list of tables. The server checks everything else,
 * table by table and field by field, when the base is imported.
 */
export function parseTemplate(text: string): Template | undefined {
  let value: unknown
  try {
    value = JSON.parse(text)
  } catch {
    return undefined
  }
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return undefined
  const doc = value as Record<string, unknown>
  if (doc.version !== TEMPLATE_VERSION) return undefined
  if (!Array.isArray(doc.tables) || doc.tables.length === 0) return undefined
  if (!doc.tables.every((table) => typeof table === 'object' && table !== null)) return undefined
  return doc as unknown as Template
}

/** Counts what a template holds, for a line that says what will be imported. */
export function templateCounts(doc: Template): { tables: number; views: number; records: boolean } {
  const tables = doc.tables ?? []
  return {
    tables: tables.length,
    views: tables.reduce((sum, table) => sum + (table.views?.length ?? 0), 0),
    records: tables.some((table) => (table.records?.length ?? 0) > 0),
  }
}
