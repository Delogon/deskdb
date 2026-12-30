// What the question before a button acts names: the record and the values, by
// what a person calls them.
import { formatClipboardCell, formatPlainCell } from '@deskdb/grid'
import { useQueryClient } from '@tanstack/react-query'
import { numberToText } from '../../../lib/api/exact'
import type { Field, Table } from '../../../lib/api/generated'
import { tableOptions, useBase, useWorkspaceMembers } from '../../../lib/api/queries'
import { recordOptions } from '../../../lib/api/records'
import { toGridColumn } from '../../../lib/fieldTypes'
import { fill, useI18n } from '../../../lib/i18n'
import { usePageText } from '../../../locales/pages'
import { useBlockPage } from './context'
import { primaryField } from './recordLabel'
import type { BlockProps } from './schema.gen'

export function useConfirmation(props: BlockProps['button']) {
  const { t, locale } = useI18n()
  const text = usePageText()
  const queryClient = useQueryClient()
  const { baseId, declared } = useBlockPage()
  const base = useBase(baseId)
  const members = useWorkspaceMembers(base.data?.workspaceId).data ?? undefined

  const table = (id: string) => queryClient.fetchQuery(tableOptions(id))

  const show = (field: Field, value: unknown, format = formatPlainCell): string => {
    if (field.type === 'number') {
      const exact = numberToText(value as number | string)
      return new Intl.NumberFormat(locale, { maximumFractionDigits: 10 }).format(exact as never)
    }
    if (field.type === 'date' || field.type === 'dateTime') {
      const at = new Date(String(value))
      if (!Number.isNaN(at.getTime())) {
        // A day has no time zone; a moment is shown in the viewer's.
        const style: Intl.DateTimeFormatOptions =
          field.type === 'date'
            ? { dateStyle: 'medium', timeZone: 'UTC' }
            : { dateStyle: 'medium', timeStyle: 'short' }
        return new Intl.DateTimeFormat(locale, style).format(at)
      }
    }
    return format(value, toGridColumn(field), members)
  }

  /** What a record is called. */
  const title = async (of: Table, recordId: string) => {
    const record = await queryClient.fetchQuery(recordOptions(of.id, recordId))
    const primary = primaryField(of)
    const value = primary ? record.values?.[primary.id] : undefined
    return (
      (primary && value != null && show(primary, value, formatClipboardCell).trim()) ||
      t.viewUntitled
    )
  }

  const written = async (field: Field, value: unknown): Promise<string> => {
    if (value === null || value === '') return text.buttonConfirmEmpty
    if (field.type === 'checkbox') return value ? text.pageFilterYes : text.pageFilterNo
    const targetId =
      field.type === 'link'
        ? field.link?.targetTableId
        : field.type === 'reference'
          ? (field.options as { tableId?: string } | null)?.tableId
          : undefined
    if (targetId) {
      const target = await table(targetId)
      const ids = (Array.isArray(value) ? value : [value]).map(String)
      return (await Promise.all(ids.map((id) => title(target, id)))).join(', ')
    }
    return show(field, value)
  }

  /** The lines that say what a press changes. */
  return async (
    recordId: string | undefined,
    values: Record<string, unknown>,
  ): Promise<string[]> => {
    const lines: string[] = []
    const variable = declared.find(({ name }) => name === props.record)
    const recordTable = variable?.tableId ?? props.tableId
    // A new record has none yet.
    if (recordId && recordTable && props.action.type !== 'create_record') {
      const name = await title(await table(recordTable), recordId)
      lines.push(fill(text.buttonConfirmRecord, { title: name }))
    }
    const entries = Object.entries(values)
    if (entries.length && props.tableId) {
      const own = await table(props.tableId)
      for (const [fieldId, value] of entries) {
        const field = own.fields?.find(({ id }) => id === fieldId)
        if (!field) continue
        const shown = await written(field, value)
        lines.push(fill(text.buttonConfirmValue, { field: field.name, value: shown }))
      }
    }
    return lines
  }
}
