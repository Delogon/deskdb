// What one request wrote, record by record, and the way to undo it.
import { useState } from 'react'
import { type Change, type UndoConflict, useChange, useUndoChange } from '../lib/api/changes'
import { describe as describeError } from '../lib/api/errors'
import { fill, type Messages, plural, useI18n } from '../lib/i18n'
import { Modal } from './Modal'
import { HistoryChange } from './RecordHistory'

const plainButton =
  'inline-flex min-h-8 items-center gap-1.5 rounded-md border border-[var(--db-border)] px-2.5 text-sm hover:bg-[var(--db-surface-hover)] disabled:opacity-40 focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'
const dangerButton =
  'inline-flex min-h-9 items-center gap-1.5 rounded-md bg-[var(--db-danger)] px-3 text-sm font-medium text-white disabled:opacity-40 focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'

function kindLabel(kind: Change['kind'], t: Messages): string {
  switch (kind) {
    case 'create':
      return t.changeKindCreate
    case 'delete':
      return t.changeKindDelete
    case 'restore':
      return t.changeKindRestore
    case 'import':
      return t.changeKindImport
    case 'undo':
      return t.changeKindUndo
    default:
      return t.changeKindUpdate
  }
}

function ConflictList({ conflicts }: { conflicts: readonly UndoConflict[] }) {
  const { t } = useI18n()
  return (
    <ul className="space-y-1 text-xs">
      {conflicts.map((conflict) => (
        <li key={`${conflict.tableId}-${conflict.recordId}-${conflict.fieldName ?? ''}`}>
          <span className="font-medium">{conflict.label || t.changeRecordFallback}</span>
          {' — '}
          {conflict.fieldName
            ? fill(t.changeConflictField, { field: conflict.fieldName, reason: conflict.reason })
            : conflict.reason}
        </li>
      ))}
    </ul>
  )
}

/**
 * One change: who made it and how big it is, the paged diffs of its records,
 * and for whoever may, the button that undoes it. A refused undo lists the
 * records that changed since and offers to undo the rest.
 */
export function ChangeView({
  changeId,
  onOpenChange,
}: {
  changeId: string
  /** Opens another change, such as the one an undo made. */
  onOpenChange?: (id: string) => void
}) {
  const { t, locale } = useI18n()
  const query = useChange(changeId)
  const undo = useUndoChange(changeId)
  const [conflicts, setConflicts] = useState<UndoConflict[] | null>(null)
  const when = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' })

  if (query.isError) {
    return (
      <p role="alert" className="text-sm text-[var(--db-danger)]">
        {t.changeLoadFailed}
      </p>
    )
  }
  const change = query.data?.pages[0]?.change
  if (!change) {
    return (
      <p role="status" className="text-sm text-[var(--db-text-muted)]">
        {t.loading}
      </p>
    )
  }
  const diffs = query.data?.pages.flatMap((page) => page.diffs ?? []) ?? []
  const count = plural(locale, change.recordCount, {
    one: t.changeRecordsOne,
    other: fill(t.changeRecordsOther, { count: change.recordCount }),
  })
  const outcome = undo.data
  const done = outcome?.kind === 'done' ? outcome.result : undefined
  const refused = conflicts ?? (outcome?.kind === 'conflicts' ? outcome.conflicts : null)
  const run = (partial: boolean) =>
    undo.mutate(partial, {
      onSuccess: (result) => setConflicts(result.kind === 'conflicts' ? result.conflicts : null),
    })

  return (
    <div className="space-y-4">
      <header className="space-y-1">
        <h3 className="text-sm font-semibold">{kindLabel(change.kind, t)}</h3>
        <p className="flex flex-wrap items-baseline gap-x-2 text-xs text-[var(--db-text-muted)]">
          <span>
            {change.actor?.name
              ? fill(t.changeBy, { name: change.actor.name })
              : change.tokenId
                ? t.changeByToken
                : t.historySomeone}
          </span>
          <time dateTime={change.createdAt}>{when.format(new Date(change.createdAt))}</time>
          <span>{count}</span>
          {change.tableName ? <span>{change.tableName}</span> : null}
          {change.pageName ? <span>{change.pageName}</span> : null}
        </p>
        {change.state === 'running' ? (
          <p role="status" className="text-xs">
            {t.changeStateRunning}
          </p>
        ) : null}
        {change.state === 'failed' ? (
          <p role="alert" className="text-xs text-[var(--db-danger)]">
            {fill(t.changeStateFailed, { error: change.error ?? '' })}
          </p>
        ) : null}
        {change.undoneBy ? (
          <p className="text-xs">
            {t.changeUndoneBy}{' '}
            {onOpenChange ? (
              <button
                type="button"
                className="text-[var(--db-accent)] underline"
                onClick={() => onOpenChange(change.undoneBy ?? '')}
              >
                {t.historyOpenChange}
              </button>
            ) : null}
          </p>
        ) : null}
        {change.undoOf ? (
          <p className="text-xs">
            {t.changeUndoOf}{' '}
            {onOpenChange ? (
              <button
                type="button"
                className="text-[var(--db-accent)] underline"
                onClick={() => onOpenChange(change.undoOf ?? '')}
              >
                {t.changeOpenUndone}
              </button>
            ) : null}
          </p>
        ) : null}
      </header>

      {change.canUndo && !done ? (
        <div className="space-y-2">
          <p className="text-xs text-[var(--db-text-muted)]">{t.changeUndoHint}</p>
          <button
            type="button"
            className={dangerButton}
            disabled={undo.isPending}
            onClick={() => run(false)}
          >
            {undo.isPending ? t.changeUndoing : t.changeUndo}
          </button>
        </div>
      ) : change.whyNot ? (
        <p className="text-xs text-[var(--db-text-muted)]">{change.whyNot}</p>
      ) : null}

      {undo.isError ? (
        <p role="alert" className="text-xs text-[var(--db-danger)]">
          {describeError(undo.error) || t.changeUndoFailed}
        </p>
      ) : null}

      {done ? (
        <div role="status" className="space-y-1 text-xs">
          <p>
            {done.state === 'running'
              ? fill(t.changeUndoRunning, { count: done.undone })
              : fill(t.changeUndoDone, { count: done.undone })}
          </p>
          {done.conflicts?.length ? <ConflictList conflicts={done.conflicts} /> : null}
          {done.changeId && onOpenChange ? (
            <button
              type="button"
              className="text-[var(--db-accent)] underline"
              onClick={() => onOpenChange(done.changeId ?? '')}
            >
              {t.historyOpenChange}
            </button>
          ) : null}
        </div>
      ) : null}

      {refused?.length ? (
        <section
          aria-label={t.changeConflictsTitle}
          role="alert"
          className="space-y-2 rounded-md border border-[var(--db-border)] p-3"
        >
          <p className="text-sm font-medium">{t.changeConflictsTitle}</p>
          <p className="text-xs text-[var(--db-text-muted)]">{t.changeConflictsIntro}</p>
          <ConflictList conflicts={refused} />
          <button
            type="button"
            className={plainButton}
            disabled={undo.isPending}
            onClick={() => run(true)}
          >
            {t.changeUndoRest}
          </button>
        </section>
      ) : null}

      <section aria-label={t.changeDiffs} className="space-y-2">
        <h4 className="text-xs font-semibold uppercase tracking-wide text-[var(--db-text-muted)]">
          {t.changeDiffs}
        </h4>
        {diffs.length === 0 ? (
          <p className="text-xs text-[var(--db-text-muted)]">{t.changeNoDiffs}</p>
        ) : (
          <ol className="space-y-3">
            {diffs.map((diff) => (
              <li
                key={`${diff.tableId}-${diff.recordId}-${diff.action}`}
                className="space-y-1.5 border-l-2 border-[var(--db-border)] pl-3"
              >
                <p className="text-xs font-medium">
                  {diff.label || t.changeRecordFallback}
                  {diff.tableName ? (
                    <span className="font-normal text-[var(--db-text-muted)]">
                      {' · '}
                      {diff.tableName}
                    </span>
                  ) : null}
                </p>
                {diff.changes?.length ? (
                  <ul className="space-y-1.5">
                    {diff.changes.map((change) => (
                      <HistoryChange key={change.fieldId} change={change} />
                    ))}
                  </ul>
                ) : null}
              </li>
            ))}
          </ol>
        )}
        {query.hasNextPage ? (
          <button
            type="button"
            className={plainButton}
            disabled={query.isFetchingNextPage}
            onClick={() => void query.fetchNextPage()}
          >
            {t.changeMore}
          </button>
        ) : null}
      </section>
    </div>
  )
}

/** A change in a dialog. Closed when `changeId` is null; opens the changes it links to. */
export function ChangeDialog({
  changeId,
  onClose,
}: {
  changeId: string | null
  onClose: () => void
}) {
  const { t } = useI18n()
  const [shown, setShown] = useState<{ from: string | null; id: string | null }>({
    from: null,
    id: null,
  })
  // Following a link inside the dialog replaces the change until it is closed.
  const id = shown.from === changeId && shown.id ? shown.id : changeId
  return (
    <Modal
      open={changeId !== null}
      onClose={onClose}
      title={t.changeTitle}
      closeLabel={t.close}
      maxWidthClass="max-w-xl"
    >
      {id ? (
        <ChangeView changeId={id} onOpenChange={(next) => setShown({ from: changeId, id: next })} />
      ) : null}
    </Modal>
  )
}
