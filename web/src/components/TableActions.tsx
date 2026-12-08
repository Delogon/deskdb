import { ArrowDown, ArrowUp, Clock, Copy, Pencil, Trash2 } from 'lucide-react'
import { type FormEvent, useId, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import { useTableImpact } from '../lib/api/queries'
import { fill, useI18n } from '../lib/i18n'
import { ConvertTableDialog } from './ConvertTableDialog'
import { DependencyImpact } from './DependencyImpact'
import { Modal } from './Modal'
import { OverflowMenu } from './OverflowMenu'
import { RetentionDialog } from './RetentionDialog'
import { NewSummaryDialog, SummaryStatusDialog } from './SummaryDialogs'

const button =
  'inline-flex min-h-8 shrink-0 items-center gap-1.5 rounded-md px-2 text-sm text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'
const control =
  'mt-1 block w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
const choice =
  'flex cursor-pointer items-start gap-2 rounded-lg border border-[var(--db-border)] px-3 py-2 focus-within:outline-2 focus-within:outline-[var(--db-accent)]'

type Editor = { kind: 'rename' | 'duplicate' | 'trash' }

// The dialogs of time series and summary tables, in files of their own.
type TableKindDialog = 'retention' | 'newSummary' | 'summary'

interface TableActionsProps {
  tableId: string
  /** The name of the table, as the dialogs show it. */
  name: string
  /** Disables the actions while another change to the tables is under way. */
  pending?: boolean
  onRename: (name: string) => Promise<void>
  /** The name is what the copy is called; undefined lets the server choose. */
  onDuplicate: (name: string | undefined, includeRecords: boolean) => Promise<void>
  onTrash: () => Promise<void>
  /** The base, and the table's storage kind, for retention and summaries. */
  baseId?: string
  storageKind?: string
  /** Reorders the table; an action is left out when its callback is not given. */
  onMoveUp?: () => void
  onMoveDown?: () => void
}

/**
 * Rename, duplicate and move to trash for one table. Each opens a dialog that
 * asks for what it needs, so a table is never trashed by a stray click, and a
 * copy always says whether it holds the records. The callbacks run the change
 * and throw when the server refuses it; the dialog stays open and says why.
 */
export function TableActions({
  tableId,
  name,
  pending = false,
  onRename,
  onDuplicate,
  onTrash,
  baseId,
  storageKind,
  onMoveUp,
  onMoveDown,
}: TableActionsProps) {
  const { t } = useI18n()
  const [editor, setEditor] = useState<Editor>()
  const [kindDialog, setKindDialog] = useState<TableKindDialog>()
  const [newName, setNewName] = useState('')
  const [includeRecords, setIncludeRecords] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [converting, setConverting] = useState(false)
  const nameId = useId()
  const choiceId = useId()
  const impact = useTableImpact(editor?.kind === 'trash' ? tableId : undefined)
  const trashBlocked =
    editor?.kind === 'trash' && (!impact.isSuccess || impact.isFetching || impact.data.total > 0)

  const start = (next: Editor) => {
    setError(undefined)
    setNewName(
      next.kind === 'rename'
        ? name
        : next.kind === 'duplicate'
          ? Array.from(fill(t.tableCopyName, { name })).slice(0, 120).join('')
          : '',
    )
    setIncludeRecords(false)
    setEditor(next)
  }

  const save = async (event: FormEvent) => {
    event.preventDefault()
    if (!editor || busy || pending || trashBlocked) return
    setBusy(true)
    setError(undefined)
    try {
      if (editor.kind === 'rename') await onRename(newName.trim())
      else if (editor.kind === 'duplicate') {
        await onDuplicate(newName.trim() || undefined, includeRecords)
      } else await onTrash()
      setEditor(undefined)
    } catch (error) {
      setError(describeError(error))
    } finally {
      setBusy(false)
    }
  }

  const openKindDialog = (kind: TableKindDialog) => {
    setKindDialog(kind)
  }
  const disabled = busy || pending
  const actions = [
    ...(onMoveUp ? [{ label: t.tableMoveUp, Icon: ArrowUp, open: onMoveUp, danger: false }] : []),
    ...(onMoveDown
      ? [{ label: t.tableMoveDown, Icon: ArrowDown, open: onMoveDown, danger: false }]
      : []),
    {
      label: t.tableRename,
      Icon: Pencil,
      open: () => start({ kind: 'rename' }),
      danger: false,
    },
    {
      label: t.tableDuplicate,
      Icon: Copy,
      open: () => start({ kind: 'duplicate' }),
      danger: false,
    },
    {
      label: t.convertMenu,
      Icon: Clock,
      open: () => setConverting(true),
      danger: false,
    },
    {
      label: t.tableTrash,
      Icon: Trash2,
      open: () => start({ kind: 'trash' }),
      danger: true,
    },
    // Retention and summaries of a time series, the status of a summary.
    ...(baseId && storageKind === 'time_series'
      ? [
          {
            label: t.retentionMenu,
            Icon: Pencil,
            open: () => openKindDialog('retention'),
            danger: false,
          },
          {
            label: t.summaryNewMenu,
            Icon: Copy,
            open: () => openKindDialog('newSummary'),
            danger: false,
          },
        ]
      : []),
    ...(baseId && storageKind === 'summary'
      ? [
          {
            label: t.summaryStatusMenu,
            Icon: Pencil,
            open: () => openKindDialog('summary'),
            danger: false,
          },
        ]
      : []),
  ]
  const title =
    editor?.kind === 'rename'
      ? t.tableRename
      : editor?.kind === 'duplicate'
        ? t.tableDuplicate
        : t.tableTrash

  return (
    <div className="relative inline-flex items-center">
      <OverflowMenu
        label={fill(t.tableActions, { name })}
        disabled={disabled}
        items={actions.map(({ label, Icon, open: onSelect, danger }) => ({
          key: label,
          label,
          Icon,
          onSelect,
          danger,
        }))}
      />

      {baseId ? (
        <>
          <RetentionDialog
            baseId={baseId}
            tableId={tableId}
            name={name}
            open={kindDialog === 'retention'}
            onClose={() => setKindDialog(undefined)}
          />
          <NewSummaryDialog
            baseId={baseId}
            tableId={tableId}
            name={name}
            open={kindDialog === 'newSummary'}
            onClose={() => setKindDialog(undefined)}
          />
          <SummaryStatusDialog
            baseId={baseId}
            tableId={tableId}
            name={name}
            open={kindDialog === 'summary'}
            onClose={() => setKindDialog(undefined)}
          />
        </>
      ) : null}

      <Modal
        open={Boolean(editor)}
        onClose={() => setEditor(undefined)}
        closeLabel={t.close}
        title={title}
      >
        {editor ? (
          <form onSubmit={save} className="space-y-4">
            {editor.kind === 'trash' ? (
              <>
                <p className="text-sm">{fill(t.tableTrashConfirm, { name })}</p>
                {impact.isPending || impact.isFetching ? (
                  <p role="status" className="text-sm">
                    {t.loading}
                  </p>
                ) : impact.error ? (
                  <p role="alert" className="text-sm text-[var(--db-danger)]">
                    {describeError(impact.error)}
                  </p>
                ) : (
                  <DependencyImpact subject="table" impact={impact.data} />
                )}
              </>
            ) : (
              <label htmlFor={nameId} className="block text-sm">
                {t.tableName}
                <input
                  id={nameId}
                  className={control}
                  value={newName}
                  onChange={(event) => setNewName(event.target.value)}
                  maxLength={120}
                  required={editor.kind === 'rename'}
                  aria-label={t.tableName}
                />
              </label>
            )}
            {editor.kind === 'duplicate' ? (
              <fieldset className="space-y-2 text-sm">
                <legend className="sr-only">{t.tableDuplicate}</legend>
                <label htmlFor={`${choiceId}-structure`} className={choice}>
                  <input
                    id={`${choiceId}-structure`}
                    type="radio"
                    name={choiceId}
                    className="mt-1"
                    checked={!includeRecords}
                    onChange={() => setIncludeRecords(false)}
                  />
                  <span>
                    <span className="block font-medium">{t.tableDuplicateStructure}</span>
                    <span className="block text-[var(--db-text-muted)]">
                      {t.tableDuplicateStructureHint}
                    </span>
                  </span>
                </label>
                <label htmlFor={`${choiceId}-records`} className={choice}>
                  <input
                    id={`${choiceId}-records`}
                    type="radio"
                    name={choiceId}
                    className="mt-1"
                    checked={includeRecords}
                    onChange={() => setIncludeRecords(true)}
                  />
                  <span>
                    <span className="block font-medium">{t.tableDuplicateRecords}</span>
                    <span className="block text-[var(--db-text-muted)]">
                      {t.tableDuplicateRecordsHint}
                    </span>
                  </span>
                </label>
              </fieldset>
            ) : null}
            {error ? (
              <p role="alert" className="text-sm text-[var(--db-danger)]">
                {error}
              </p>
            ) : null}
            <div className="flex justify-end gap-2">
              <button type="button" className={button} onClick={() => setEditor(undefined)}>
                {t.cancel}
              </button>
              <button
                type="submit"
                className={`${button} bg-[var(--db-accent-soft)] font-medium ${
                  editor.kind === 'trash' ? 'text-[var(--db-danger)]' : ''
                }`}
                disabled={
                  busy || pending || trashBlocked || (editor.kind === 'rename' && !newName.trim())
                }
              >
                {editor.kind === 'trash'
                  ? t.tableTrash
                  : editor.kind === 'duplicate'
                    ? t.create
                    : t.save}
              </button>
            </div>
          </form>
        ) : null}
      </Modal>
      {converting ? (
        <ConvertTableDialog tableId={tableId} name={name} onClose={() => setConverting(false)} />
      ) : null}
    </div>
  )
}
