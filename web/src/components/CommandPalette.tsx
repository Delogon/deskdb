import { useNavigate } from '@tanstack/react-router'
import { Search } from 'lucide-react'
import { Fragment, useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import type { BaseSearch, SearchResult } from '../lib/api/queries'
import type { SearchMode } from '../lib/api/searchMeaning'
import { describeHit, openHit } from '../lib/baseSearch'
import { type Messages, useI18n } from '../lib/i18n'
import { SearchNotes } from './SearchMatchingHint'

export interface PaletteCommand {
  id: string
  label: string
  group: string
  shortcut?: string
  onSelect: () => void
}

// One row the keyboard can reach: a command, a result of the base search, or
// the row that asks for more results or for another try.
type Item =
  | { key: string; command: PaletteCommand }
  | { key: string; hit: SearchResult; command: PaletteCommand }
  | { key: string; more: true }
  | { key: string; retry: true }

const isCommand = (item: Item) => 'command' in item && !('hit' in item)

function matchedLabel(hit: SearchResult, t: Messages): string {
  const how =
    hit.matchedBy === 'both'
      ? t.searchMatchedBoth
      : hit.matchedBy === 'meaning'
        ? t.searchMatchedMeaning
        : t.searchMatchedText
  return hit.matchedField ? `${how} (${hit.matchedField})` : how
}

function noticeText(notice: string, t: Messages): string {
  switch (notice) {
    case 'budget':
      return t.searchNoticeBudget
    case 'rate_limit':
      return t.searchNoticeRate
    case 'model':
      return t.searchNoticeModel
    case 'unavailable':
      return t.searchNoticeUnavailable
    default:
      return t.searchNoticeProvider
  }
}

const noticeClass = 'px-3 py-6 text-center text-sm text-[var(--db-text-muted)]'
const headerClass =
  'px-3 pt-3 pb-1 text-[11px] font-semibold tracking-wide text-[var(--db-text-muted)] uppercase'

export function CommandPalette({
  open,
  onClose,
  commands,
  search,
  onQueryChange,
  searchModes,
  searchMode = 'text',
  onSearchModeChange,
}: {
  open: boolean
  onClose: () => void
  commands: readonly PaletteCommand[]
  /**
   * What a search of the current base found for the typed text. Without it,
   * the palette only filters its commands.
   */
  search?: BaseSearch
  /** Receives the typed text whenever it changes, including when it is cleared. */
  onQueryChange?: (text: string) => void
  /** The searches the base offers (M7-D16); the switch shows when it has more than text. */
  searchModes?: readonly string[]
  searchMode?: SearchMode
  onSearchModeChange?: (mode: SearchMode) => void
}) {
  const { t } = useI18n()
  const navigate = useNavigate()
  const dialogRef = useRef<HTMLDialogElement>(null)
  const inputRef = useRef<HTMLInputElement>(null)
  const [query, setQuery] = useState('')
  const [activeIndex, setActiveIndex] = useState(0)
  const titleId = useId()
  const pressedOutside = useRef(false)
  // The latest listener, so that opening the palette need not depend on it.
  const reportQuery = useRef(onQueryChange)
  reportQuery.current = onQueryChange

  const changeQuery = (text: string) => {
    setQuery(text)
    setActiveIndex(0)
    reportQuery.current?.(text)
  }

  useEffect(() => {
    const dialog = dialogRef.current
    if (!dialog) return
    if (open && !dialog.open) {
      setQuery('')
      setActiveIndex(0)
      reportQuery.current?.('')
      dialog.showModal()
      requestAnimationFrame(() => inputRef.current?.focus())
    } else if (!open && dialog.open) {
      dialog.close()
    }
  }, [open])

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return commands
    return commands.filter(
      (cmd) => cmd.label.toLowerCase().includes(q) || cmd.group.toLowerCase().includes(q),
    )
  }, [commands, query])

  // With a base to search, what was typed is looked up in it, and the results
  // come before the commands that match the same text.
  const searching = Boolean(search) && query.trim() !== ''
  const hits = searching && search && !search.pending && !search.failed ? search.hits : []
  const items = useMemo<Item[]>(() => {
    if (!searching || !search) return filtered.map((command) => ({ key: command.id, command }))
    const out: Item[] = []
    if (search.failed) out.push({ key: 'search:retry', retry: true })
    for (const hit of hits) {
      const id = `hit:${hit.kind}:${hit.id}`
      out.push({
        key: id,
        hit,
        command: {
          id,
          ...describeHit(hit, t),
          onSelect: () => openHit(navigate, search.baseId, hit),
        },
      })
    }
    if (search.hasMore) out.push({ key: 'search:more', more: true })
    return [...out, ...filtered.map((command) => ({ key: command.id, command }))]
  }, [searching, search, hits, filtered, navigate, t])
  const firstCommand = items.findIndex(isCommand)

  const safeIndex = items.length > 0 ? Math.min(activeIndex, items.length - 1) : 0

  // The row the keyboard is on stays in view. React calls this when a row
  // becomes the active one, and not while it stays it.
  const keepActiveVisible = useCallback((el: HTMLButtonElement | null) => {
    if (el && typeof el.scrollIntoView === 'function') el.scrollIntoView({ block: 'nearest' })
  }, [])

  const runCommand = (cmd: PaletteCommand) => {
    dialogRef.current?.close()
    cmd.onSelect()
  }

  const activate = (item: Item) => {
    if ('command' in item) runCommand(item.command)
    else if ('more' in item) search?.loadMore()
    else search?.retry()
  }

  const isOutside = (e: React.PointerEvent<HTMLDialogElement>) => {
    const dialog = dialogRef.current
    if (!dialog) return false
    const r = dialog.getBoundingClientRect()
    return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom
  }

  const rowClass = (active: boolean) =>
    `flex w-full items-center justify-between gap-3 rounded-lg px-3 py-2 text-left text-sm ${
      active
        ? 'bg-[var(--db-accent-soft)] text-[var(--db-text)]'
        : 'text-[var(--db-text)] hover:bg-[var(--db-surface-hover)]'
    }`

  const renderRow = (item: Item, idx: number) => {
    const active = idx === safeIndex
    if ('more' in item) {
      return (
        <li key={item.key}>
          <button
            type="button"
            ref={active ? keepActiveVisible : undefined}
            aria-current={active ? 'true' : undefined}
            disabled={search?.loadingMore}
            onClick={() => activate(item)}
            onMouseEnter={() => setActiveIndex(idx)}
            className={rowClass(active)}
          >
            <span className="truncate text-[var(--db-text-muted)]">
              {search?.loadingMore ? t.loading : t.searchShowMore}
            </span>
          </button>
        </li>
      )
    }
    if ('retry' in item) {
      return (
        <li key={item.key}>
          <button
            type="button"
            ref={active ? keepActiveVisible : undefined}
            aria-current={active ? 'true' : undefined}
            onClick={() => activate(item)}
            onMouseEnter={() => setActiveIndex(idx)}
            className={rowClass(active)}
          >
            <span className="truncate">{t.retry}</span>
          </button>
        </li>
      )
    }
    return (
      <Fragment key={item.key}>
        {searching && idx === firstCommand && <li className={headerClass}>{t.paletteCommands}</li>}
        <li>
          <button
            type="button"
            ref={active ? keepActiveVisible : undefined}
            aria-current={active ? 'true' : undefined}
            onClick={() => activate(item)}
            onMouseEnter={() => setActiveIndex(idx)}
            className={rowClass(active)}
          >
            <span className="truncate">{item.command.label}</span>{' '}
            <span className="ml-3 min-w-0 truncate text-xs text-[var(--db-text-muted)]">
              {'hit' in item && item.hit.matchedBy ? `${matchedLabel(item.hit, t)} · ` : ''}
              {item.command.shortcut ?? item.command.group}
            </span>
          </button>
        </li>
      </Fragment>
    )
  }

  return (
    <dialog
      ref={dialogRef}
      aria-labelledby={titleId}
      {...({ closedby: 'any' } as Record<string, string>)}
      onClose={() => {
        if (dialogRef.current) dialogRef.current.returnValue = ''
        onClose()
      }}
      onPointerDown={(e) => {
        if (!('closedBy' in HTMLDialogElement.prototype)) {
          pressedOutside.current = isOutside(e)
        }
      }}
      onPointerUp={(e) => {
        if (
          !('closedBy' in HTMLDialogElement.prototype) &&
          pressedOutside.current &&
          isOutside(e)
        ) {
          dialogRef.current?.close()
        }
        pressedOutside.current = false
      }}
      className="mx-auto mt-20 w-[calc(100%-2rem)] max-w-lg rounded-xl border border-[var(--db-border)] bg-[var(--db-surface)] p-0 text-[var(--db-text)] shadow-2xl"
    >
      <h1 id={titleId} className="sr-only">
        {t.commandPalette}
      </h1>
      <div className="flex items-center gap-2.5 border-b border-[var(--db-border)] px-4 py-3">
        <Search aria-hidden="true" className="h-4 w-4 shrink-0 text-[var(--db-text-muted)]" />
        <input
          ref={inputRef}
          type="search"
          value={query}
          aria-label={t.commandPalette}
          placeholder={search ? t.commandPlaceholderInBase : t.commandPlaceholder}
          onChange={(e) => changeQuery(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Escape') {
              // The Esc key closes the palette. Left alone, a search box
              // would only clear its text the first time.
              e.preventDefault()
              dialogRef.current?.close()
            } else if (e.key === 'ArrowDown') {
              e.preventDefault()
              setActiveIndex((i) => (items.length > 0 ? (i + 1) % items.length : 0))
            } else if (e.key === 'ArrowUp') {
              e.preventDefault()
              setActiveIndex((i) => (items.length > 0 ? (i - 1 + items.length) % items.length : 0))
            } else if (e.key === 'Enter' && items[safeIndex]) {
              e.preventDefault()
              activate(items[safeIndex])
            }
          }}
          className="w-full bg-transparent text-sm text-[var(--db-text)] placeholder:text-[var(--db-text-muted)] outline-none"
        />
        <kbd className="rounded border border-[var(--db-border)] px-1.5 py-0.5 text-[11px] text-[var(--db-text-muted)]">
          Esc
        </kbd>
      </div>
      {search && searchModes && searchModes.length > 1 && (
        <fieldset className="flex items-center gap-3 border-b border-[var(--db-border)] px-4 py-2 text-xs">
          <legend className="sr-only">{t.searchModeLabel}</legend>
          {(['text', 'meaning', 'hybrid'] as const)
            .filter((mode) => searchModes.includes(mode))
            .map((mode) => (
              <label key={mode} className="flex items-center gap-1">
                <input
                  type="radio"
                  name="search-mode"
                  checked={searchMode === mode}
                  onChange={() => onSearchModeChange?.(mode)}
                />
                {mode === 'text'
                  ? t.searchModeText
                  : mode === 'meaning'
                    ? t.searchModeMeaning
                    : t.searchModeHybrid}
              </label>
            ))}
        </fieldset>
      )}
      <ul className="max-h-80 overflow-y-auto p-2" aria-label={t.commandPalette}>
        {searching && searchMode !== 'text' && (
          <li className="px-3 py-1 text-xs text-[var(--db-text-muted)]">{t.searchMeaningCost}</li>
        )}
        {searching && search?.notice && (
          <li role="status" className="px-3 py-1 text-xs text-[var(--db-text-muted)]">
            {noticeText(search.notice, t)}
          </li>
        )}
        {searching && <li className={headerClass}>{t.searchInBase}</li>}
        {searching && search?.pending && <li className={noticeClass}>{t.searchSearching}</li>}
        {searching && search?.failed && <li className={noticeClass}>{t.searchFailed}</li>}
        {searching &&
          !search?.pending &&
          !search?.failed &&
          hits.length === 0 &&
          !search?.hasMore && <li className={noticeClass}>{t.searchNothing}</li>}
        {searching && search && !search.pending && !search.failed && (
          <SearchNotes search={search} />
        )}
        {items.map(renderRow)}
        {searching && filtered.length === 0 && <li className={noticeClass}>{t.noCommands}</li>}
        {!searching && items.length === 0 && <li className={noticeClass}>{t.noCommands}</li>}
      </ul>
    </dialog>
  )
}
