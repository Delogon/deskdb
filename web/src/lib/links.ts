// What the client knows about links: how a value is read, how a linked record
// is named, and who claims a record in a one-to-many link. The server keeps
// the rules; these helpers only repeat the ones it can see ahead of a write.
import {
  formatClipboardCell,
  type GridColumn,
  type GridUser,
  getLinkIds,
  getLinkOptions,
  type LinkFieldOptions,
  type LinkRecord,
} from '@deskdb/grid'
import type { Record as ApiRecord, Field, Table } from './api/queries'

export type { LinkFieldOptions, LinkRecord }
export { getLinkIds, getLinkOptions }

/** The field a record is shown by: its primary field, or the first one. */
export function primaryField(table: Table | undefined): Field | undefined {
  const fields = table?.fields ?? []
  return fields.find((field) => field.isPrimary) ?? fields[0]
}

/** A field as the grid sees it, which is what formats its values. */
export function fieldColumn(field: Pick<Field, 'id' | 'name' | 'type' | 'options'>): GridColumn {
  return {
    id: field.id,
    name: field.name,
    type: field.type,
    options: (field.options ?? undefined) as Record<string, unknown> | undefined,
  }
}

/** The typed options of a link field, from `link` or from the raw options. */
export function linkOptionsOf(
  field: Pick<Field, 'type' | 'link' | 'options'> | undefined,
): LinkFieldOptions | undefined {
  if (field?.type !== 'link') return undefined
  return getLinkOptions({
    id: '',
    name: '',
    type: 'link',
    link: field.link,
    options: (field.options ?? undefined) as Record<string, unknown> | undefined,
  })
}

/**
 * What a record is called: its primary value, or the given placeholder when
 * that value is blank. A blank title always reads the same, in a cell, in the
 * picker and on a chip.
 */
export function recordLabel(
  record: Pick<ApiRecord, 'values'>,
  primary: Field | undefined,
  untitled: string,
  users: readonly GridUser[] = [],
): string {
  if (!primary) return untitled
  const text = formatClipboardCell(record.values?.[primary.id], fieldColumn(primary), users)
  return text.trim() || untitled
}

/** Maps each linked record to the records that link to it through one field. */
export function linkClaims(
  records: Iterable<Pick<ApiRecord, 'id' | 'values'>>,
  fieldId: string,
): Map<string, string[]> {
  const claims = new Map<string, string[]>()
  for (const record of records) {
    for (const target of getLinkIds(record.values?.[fieldId])) {
      const sources = claims.get(target)
      if (sources) sources.push(record.id)
      else claims.set(target, [record.id])
    }
  }
  return claims
}

/** Puts every claim of `additions` into `claims`. */
export function mergeClaims(
  claims: Map<string, string[]>,
  additions: ReadonlyMap<string, readonly string[]>,
): Map<string, string[]> {
  for (const [target, sources] of additions) {
    const known = claims.get(target)
    claims.set(target, known ? [...new Set([...known, ...sources])] : [...sources])
  }
  return claims
}
