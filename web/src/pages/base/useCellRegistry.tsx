import { createCellRegistry, defaultCellRegistry } from '@deskdb/grid'
import { lazy, Suspense, useMemo } from 'react'
import { AttachmentGridCell } from '../../components/AttachmentField'
import { useI18n } from '../../lib/i18n'

const LazyRichTextEditor = lazy(() =>
  import('../../components/RichTextEditor').then((m) => ({ default: m.RichTextEditor })),
)

/** The grid's cell plugins, plus the ones that need the table: attachments and rich text. */
export function useCellRegistry(tableId: string | undefined) {
  const { t } = useI18n()
  return useMemo(() => {
    const baseLongText = defaultCellRegistry.longText
    if (!baseLongText) return defaultCellRegistry
    return createCellRegistry({
      attachment: {
        render: (ctx) =>
          tableId ? (
            <AttachmentGridCell
              path={{ tableId, recordId: ctx.row.id, fieldId: ctx.column.id }}
              value={ctx.value}
              onOpen={ctx.openRecord}
            />
          ) : null,
      },
      longText: {
        ...baseLongText,
        render: baseLongText.render,
        editor: (ctx) => {
          if (ctx.column.options?.richText === true) {
            const initial =
              ctx.initialInput !== undefined
                ? ctx.initialInput
                : ctx.value == null
                  ? ''
                  : String(ctx.value)
            return (
              <div className="absolute left-0 top-0 z-40 w-96 max-w-[90vw]">
                <Suspense
                  fallback={
                    <div className="rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-elevated)] p-3 text-xs text-[var(--db-text-muted)] shadow-lg">
                      {t.loading}
                    </div>
                  }
                >
                  <LazyRichTextEditor
                    value={initial}
                    ariaLabel={ctx.column.name}
                    saveLabel={t.save}
                    cancelLabel={t.cancel}
                    onCommit={(val) => ctx.commit(val, 'none')}
                    onCancel={ctx.cancel}
                  />
                </Suspense>
              </div>
            )
          }
          return baseLongText.editor?.(ctx)
        },
      },
    })
  }, [tableId, t.loading, t.save, t.cancel])
}
