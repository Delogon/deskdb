import {
  ArrowDown,
  ArrowUp,
  CalendarDays,
  ChartLine,
  ChevronDown,
  Columns3,
  GalleryHorizontal,
  LayoutList,
  Link2,
  ListTree,
  LockKeyhole,
  MoreHorizontal,
  Network,
  Plus,
  Table2,
  TextCursorInput,
  UserRound,
} from 'lucide-react'
import { type FormEvent, useEffect, useRef, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import type { View } from '../lib/api/queries'
import { fill, useI18n } from '../lib/i18n'
import { Modal } from './Modal'
import { type LinkAction, PublishLinkDialog } from './PublishLinkDialog'

const kinds = [
  { id: 'grid', icon: Table2, message: 'viewGrid' },
  { id: 'kanban', icon: Columns3, message: 'viewKanban' },
  { id: 'calendar', icon: CalendarDays, message: 'viewCalendar' },
  { id: 'gallery', icon: GalleryHorizontal, message: 'viewGallery' },
  { id: 'form', icon: TextCursorInput, message: 'viewForm' },
  { id: 'list', icon: LayoutList, message: 'viewList' },
  { id: 'chart', icon: ChartLine, message: 'viewChart' },
  { id: 'tree', icon: ListTree, message: 'viewTree' },
  { id: 'network', icon: Network, message: 'viewNetwork' },
] as const

/** The icon of a kind of view, for anything that lists views. */
export function viewKindIcon(kind: View['kind']) {
  return (kinds.find((candidate) => candidate.id === kind) ?? kinds[0]).icon
}

const button =
  'inline-flex min-h-8 shrink-0 items-center gap-1.5 rounded-md px-2 text-sm text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'
const control =
  'mt-1 block w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'

type Editor = { kind: 'create' } | { kind: 'rename' | 'duplicate' | 'trash'; view: View }

interface ViewSwitcherProps {
  views: readonly View[]
  selected?: View
  pending: boolean
  onSelect: (id: string) => void
  onCreate: (name: string, type: View['kind'], personal: boolean) => Promise<void>
  onRename: (id: string, name: string) => Promise<void>
  onDuplicate: (id: string, name: string) => Promise<void>
  onMove: (view: View, offset: number) => Promise<void>
  onTrash: (id: string) => Promise<void>
  onLock: (view: View) => Promise<void>
  onShare: (view: View) => Promise<void>
  /** Whether the user may change views shared with the workspace. Personal views are always theirs. */
  canEditShared?: boolean
  /** Whether the user may publish or revoke public links. */
  canShare?: boolean
}

export function ViewSwitcher({
  views,
  selected,
  pending,
  onSelect,
  onCreate,
  onRename,
  onDuplicate,
  onMove,
  onTrash,
  onLock,
  onShare,
  canEditShared = true,
  canShare = true,
}: ViewSwitcherProps) {
  const { t } = useI18n()
  const ref = useRef<HTMLDivElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  const [open, setOpen] = useState(false)
  const [manage, setManage] = useState<string>()
  const [editor, setEditor] = useState<Editor>()
  const [name, setName] = useState('')
  const [type, setType] = useState<View['kind']>('grid')
  const [personal, setPersonal] = useState(false)
  const [link, setLink] = useState<LinkAction>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()

  useEffect(() => {
    if (!open || editor) return
    const dismissOutside = (event: PointerEvent) => {
      if (event.target instanceof Node && !ref.current?.contains(event.target)) setOpen(false)
    }
    const dismissOnEscape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setOpen(false)
        trigger.current?.focus()
      }
    }
    window.addEventListener('pointerdown', dismissOutside)
    window.addEventListener('keydown', dismissOnEscape)
    return () => {
      window.removeEventListener('pointerdown', dismissOutside)
      window.removeEventListener('keydown', dismissOnEscape)
    }
  }, [open, editor])

  const start = (next: Editor) => {
    setError(undefined)
    setName(
      next.kind === 'rename'
        ? next.view.name
        : next.kind === 'duplicate'
          ? Array.from(fill(t.viewCopyName, { name: next.view.name }))
              .slice(0, 120)
              .join('')
          : '',
    )
    setType('grid')
    setPersonal(!canEditShared)
    setEditor(next)
  }

  const run = async (action: () => Promise<void>) => {
    if (busy) return false
    setBusy(true)
    setError(undefined)
    try {
      await action()
      return true
    } catch (error) {
      setError(describeError(error))
      return false
    } finally {
      setBusy(false)
    }
  }

  const save = async (event: FormEvent) => {
    event.preventDefault()
    if (!editor) return
    const task = () => {
      if (editor.kind === 'create') return onCreate(name.trim(), type, personal)
      if (editor.kind === 'rename') return onRename(editor.view.id, name.trim())
      if (editor.kind === 'duplicate') return onDuplicate(editor.view.id, name.trim())
      return onTrash(editor.view.id)
    }
    if (await run(task)) {
      setEditor(undefined)
      if (editor.kind !== 'rename') setOpen(false)
    }
  }

  const Icon = (kinds.find((kind) => kind.id === selected?.kind) ?? kinds[0]).icon
  const sharedCount = views.filter((view) => !view.personal).length
  const panelError = error ? (
    <p role="alert" className="p-2 text-sm text-[var(--db-danger)]">
      {error}
    </p>
  ) : null
  return (
    <div ref={ref} className="relative min-w-0">
      <button
        ref={trigger}
        type="button"
        aria-expanded={open}
        aria-label={fill(t.viewSwitcher, { name: selected?.name ?? t.kindView })}
        onClick={() => {
          setOpen(!open)
          setError(undefined)
        }}
        className={`${button} max-w-48 bg-[var(--db-surface-subtle)] font-medium`}
      >
        <Icon size={15} aria-hidden="true" className="shrink-0 text-[var(--db-accent)]" />
        <span className="truncate">{selected?.name ?? t.gridView}</span>
        {selected?.locked ? <LockKeyhole size={13} aria-label={t.viewLocked} /> : null}
        <ChevronDown size={14} aria-hidden="true" className="shrink-0" />
      </button>

      {open ? (
        <aside
          aria-label={t.kindView}
          className="absolute top-full left-0 z-[60] mt-1.5 max-h-[70dvh] w-72 max-w-[calc(100vw-2rem)] overflow-auto rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-elevated)] p-2 shadow-xl"
        >
          <button
            type="button"
            className={`${button} mb-1 w-full font-medium`}
            onClick={() => start({ kind: 'create' })}
            disabled={pending}
          >
            <Plus size={16} aria-hidden="true" />
            {t.viewCreate}
          </button>
          {!editor ? panelError : null}
          {[false, true].map((isPersonal) => {
            const group = views.filter((view) => view.personal === isPersonal)
            if (!group.length) return null
            return (
              <div
                key={String(isPersonal)}
                className="border-t border-[var(--db-border-subtle)] py-2"
              >
                <p className="px-2 pb-1 text-[11px] font-semibold text-[var(--db-text-muted)]">
                  {isPersonal ? t.viewPersonal : t.viewShared}
                </p>
                {group.map((view, index) => {
                  const KindIcon = (kinds.find((kind) => kind.id === view.kind) ?? kinds[0]).icon
                  return (
                    <div key={view.id}>
                      <div className="flex items-center rounded-md">
                        <button
                          type="button"
                          aria-current={selected?.id === view.id ? 'page' : undefined}
                          onClick={() => {
                            onSelect(view.id)
                            setOpen(false)
                          }}
                          className={`${button} min-w-0 flex-1 text-left aria-[current=page]:bg-[var(--db-accent-soft)]`}
                        >
                          <KindIcon
                            size={15}
                            aria-hidden="true"
                            className="shrink-0 text-[var(--db-accent)]"
                          />
                          <span className="truncate">{view.name}</span>
                          {view.locked ? <LockKeyhole size={12} aria-label={t.viewLocked} /> : null}
                        </button>
                        <button
                          type="button"
                          aria-label={fill(t.viewManage, { name: view.name })}
                          aria-expanded={manage === view.id}
                          onClick={() => {
                            setManage(manage === view.id ? undefined : view.id)
                            setError(undefined)
                          }}
                          className={button}
                        >
                          <MoreHorizontal size={16} aria-hidden="true" />
                        </button>
                      </div>
                      {manage === view.id ? (
                        <div className="mb-1 flex flex-wrap gap-0.5 rounded-md bg-[var(--db-surface-subtle)] p-1">
                          {view.personal || canEditShared ? (
                            <button
                              type="button"
                              className={button}
                              onClick={() => start({ kind: 'rename', view })}
                              disabled={busy || pending}
                            >
                              {t.viewRename}
                            </button>
                          ) : null}
                          {!view.personal && canShare ? (
                            <>
                              <button
                                type="button"
                                className={button}
                                disabled={busy || pending}
                                onClick={() => setLink({ kind: 'publish', view })}
                              >
                                {t.viewPublishPublicLink}
                              </button>
                              <button
                                type="button"
                                className={button}
                                disabled={busy || pending}
                                onClick={() => setLink({ kind: 'revoke', view })}
                              >
                                {t.viewRevokePublicLink}
                              </button>
                            </>
                          ) : null}
                          {view.personal || canEditShared ? (
                            <>
                              <button
                                type="button"
                                className={button}
                                onClick={() => start({ kind: 'duplicate', view })}
                                disabled={busy || pending}
                              >
                                {t.viewDuplicate}
                              </button>
                              <button
                                type="button"
                                className={button}
                                onClick={() => void run(() => onLock(view))}
                                disabled={busy || pending}
                              >
                                {view.locked ? t.viewUnlock : t.viewLock}
                              </button>
                            </>
                          ) : null}
                          <button
                            type="button"
                            className={button}
                            onClick={() => void run(() => onShare(view))}
                            disabled={busy}
                          >
                            <Link2 size={14} aria-hidden="true" />
                            {t.viewShare}
                          </button>
                          {view.personal || canEditShared ? (
                            <>
                              <button
                                type="button"
                                aria-label={t.viewMoveUp}
                                title={t.viewMoveUp}
                                className={button}
                                onClick={() => void run(() => onMove(view, -1))}
                                disabled={index === 0 || busy || pending}
                              >
                                <ArrowUp size={14} aria-hidden="true" />
                              </button>
                              <button
                                type="button"
                                aria-label={t.viewMoveDown}
                                title={t.viewMoveDown}
                                className={button}
                                onClick={() => void run(() => onMove(view, 1))}
                                disabled={index === group.length - 1 || busy || pending}
                              >
                                <ArrowDown size={14} aria-hidden="true" />
                              </button>
                              <button
                                type="button"
                                className={`${button} text-[var(--db-danger)]`}
                                onClick={() => start({ kind: 'trash', view })}
                                disabled={busy || pending || (!view.personal && sharedCount <= 1)}
                              >
                                {t.viewTrash}
                              </button>
                            </>
                          ) : null}
                        </div>
                      ) : null}
                    </div>
                  )
                })}
              </div>
            )
          })}
        </aside>
      ) : null}

      <Modal
        open={Boolean(editor)}
        onClose={() => setEditor(undefined)}
        closeLabel={t.close}
        title={
          editor?.kind === 'rename'
            ? t.viewRename
            : editor?.kind === 'duplicate'
              ? t.viewDuplicate
              : editor?.kind === 'trash'
                ? t.viewTrash
                : t.viewCreate
        }
      >
        {editor ? (
          <form onSubmit={save} className="space-y-4">
            {panelError}
            {editor.kind === 'trash' ? (
              <p className="text-sm">{fill(t.viewTrashConfirm, { name: editor.view.name })}</p>
            ) : (
              <label className="block text-sm">
                {t.viewName}
                <input
                  className={control}
                  value={name}
                  onChange={(event) => setName(event.target.value)}
                  maxLength={120}
                  required
                />
              </label>
            )}
            {editor.kind === 'create' ? (
              <>
                <label className="block text-sm">
                  {t.viewType}
                  <select
                    className={control}
                    value={type}
                    onChange={(event) => setType(event.target.value as View['kind'])}
                  >
                    {kinds.map(({ id, message }) => (
                      <option key={id} value={id}>
                        {t[message]}
                      </option>
                    ))}
                  </select>
                </label>
                <label className="flex items-center gap-2 text-sm">
                  <input
                    type="checkbox"
                    checked={personal}
                    disabled={!canEditShared}
                    onChange={(event) => setPersonal(event.target.checked)}
                  />
                  <UserRound size={14} aria-hidden="true" />
                  {t.viewKeepPersonal}
                </label>
              </>
            ) : null}
            <div className="flex justify-end gap-2">
              <button type="button" className={button} onClick={() => setEditor(undefined)}>
                {t.cancel}
              </button>
              <button
                type="submit"
                className={`${button} bg-[var(--db-accent-soft)] font-medium`}
                disabled={busy || (editor.kind !== 'trash' && !name.trim())}
              >
                {editor.kind === 'trash'
                  ? t.viewTrash
                  : editor.kind === 'create'
                    ? t.viewCreate
                    : t.save}
              </button>
            </div>
          </form>
        ) : null}
      </Modal>
      <PublishLinkDialog action={link} onClose={() => setLink(undefined)} />
    </div>
  )
}
