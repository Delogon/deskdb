// The page editor: the page on its grid, a side panel for what is selected,
// and one save that writes one version. Loaded when somebody opens it.
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useBlocker } from '@tanstack/react-router'
import {
  History as HistoryIcon,
  type LucideIcon,
  MoreHorizontal,
  Plus,
  Redo,
  Settings,
  Sparkles,
  TriangleAlert,
  Undo,
  X,
} from 'lucide-react'
import {
  type ReactNode,
  useCallback,
  useEffect,
  useMemo,
  useReducer,
  useRef,
  useState,
} from 'react'
import { MenuButton, MenuEntry } from '../../../components/MenuKit'
import { Modal } from '../../../components/Modal'
import { useToast } from '../../../components/Toast'
import { Button, focusRing } from '../../../components/ui'
import { ApiError, describe as describeError } from '../../../lib/api/errors'
import {
  type Page,
  type PageBlock,
  type PageDocument,
  type PageProblem,
  type PageVariable,
  pageKeys,
} from '../../../lib/api/pages'
import { useBase, useTables, useWorkspaceMembers } from '../../../lib/api/queries'
import { fill, plural, useI18n } from '../../../lib/i18n'
import { useDebouncedValue } from '../../../lib/useDebouncedValue'
import { useMediaQuery } from '../../../lib/useMediaQuery'
import { usePageText } from '../../../locales/pages'
import { BlockPageContext } from '../blocks/context'
import { readingOrder, useDocument } from '../PageBody'
import type { PageSearch } from '../pageVariables'
import { usePageRealtime } from '../usePageRealtime'
import { AddBlockDialog, blockName, type NewBlock } from './AddBlockDialog'
import { AskAgentDialog } from './AskAgentDialog'
import {
  checkPage,
  PageProblemsError,
  restoreVersion,
  savePage,
  useBlockCatalogue,
  usePageVersion,
} from './api'
import { BlockActions, BlockForm } from './BlockForm'
import { Canvas } from './Canvas'
import { type EditorKit, EditorKitContext } from './context'
import { sizeOf } from './defaults'
import { useScrolls } from './focus'
import { duplicate, freeId, freePlace, insertAbove, place } from './grid'
import { type Draft, historyReducer, startHistory } from './history'
import { namesById } from './names'
import { PageSettings } from './PageSettings'
import { SoftButton } from './SoftButton'
import type { PropSchema } from './schema'
import { useDraftData } from './useDraftData'
import { Versions, versionLine } from './Versions'
import { renameVariable, usersOf } from './variables'

const draftOf = (page: Pick<Page, 'name' | 'icon' | 'document'>): Draft => ({
  name: page.name,
  icon: page.icon,
  document: page.document,
})

const same = (a: unknown, b: unknown) => a === b || JSON.stringify(a) === JSON.stringify(b)

/** How long typing pauses before the document is checked and its data read. */
const PAUSE = 400

const none: readonly PageVariable[] = []

/** Nothing has the focus, or the page itself. */
const focusLost = () => !window.document.activeElement?.closest('body *')

export interface PageEditorProps {
  page: Page
  timeZone: string | undefined
  search: PageSearch
  onSearch: (change: (search: PageSearch) => PageSearch) => void
  /** Opens the instructions for connecting an agent. */
  onConnectAgent: () => void
  /** The blocks stand below each other, as on a phone. */
  stacked: boolean
  onClose: () => void
}

export function PageEditor({
  page,
  timeZone,
  search,
  onSearch,
  onConnectAgent,
  stacked,
  onClose,
}: PageEditorProps) {
  const { t, locale } = useI18n()
  const text = usePageText()
  const { notify } = useToast()
  const queryClient = useQueryClient()
  const [history, dispatch] = useReducer(historyReducer, draftOf(page), startHistory)
  const draft = history.present
  const { document } = draft
  /** What the draft was made from: the stored page, and the draft it stands for. */
  const [saved, setSaved] = useState({ page, draft: draftOf(page) })
  const [selected, setSelected] = useState<string>()
  const [panel, setPanel] = useState<'settings' | 'history'>()
  const [version, setVersion] = useState<number>()
  const [adding, setAdding] = useState(false)
  const [asking, setAsking] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string>()
  const scroller = useRef<HTMLDivElement>(null)
  const scrolled = useRef<HTMLDivElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)
  const toolbar = useRef<HTMLDivElement>(null)
  const addButton = useRef<HTMLButtonElement>(null)
  /** Beside the page there is no room for the panel: it opens over it. */
  const compact = !useMediaQuery('(min-width: 1024px)')
  const [sheet, setSheet] = useState(false)
  /** A version was chosen in the sheet, which made way for it. */
  const toBanner = useRef(false)
  const [removed, setRemoved] = useState({ name: '', count: 0 })

  const catalogue = useBlockCatalogue()
  const kinds = catalogue.data
  const schemas = useMemo(
    () => new Map((kinds ?? []).map((info) => [info.name, info.schema as PropSchema])),
    [kinds],
  )
  const withData = useMemo(
    () => new Set((kinds ?? []).filter((info) => info.hasData).map((info) => info.name)),
    [kinds],
  )

  // ------------------------------------------------------------ changes

  const change = useCallback(
    (to: (document: PageDocument) => PageDocument, key?: string, join?: boolean) =>
      dispatch({
        type: 'change',
        key,
        join,
        to: (current) => {
          const next = to(current.document)
          return next === current.document ? current : { ...current, document: next }
        },
      }),
    [],
  )
  const setBlocks = useCallback(
    (blocks: PageBlock[], key?: string) =>
      change((current) => (same(blocks, current.blocks) ? current : { ...current, blocks }), key),
    [change],
  )
  const setBlock = useCallback(
    (id: string, props: PageBlock['props'], key?: string) =>
      change(
        (current) => ({
          ...current,
          blocks: current.blocks.map((block) => (block.id === id ? { ...block, props } : block)),
        }),
        key,
      ),
    [change],
  )

  /** What gets the focus next: what had it is gone. */
  const [toFocus, focusOn] = useReducer(
    (_: { find: () => Element | null } | undefined, find: () => Element | null) => ({ find }),
    undefined,
  )
  // A dialog gives the focus back when it closes, so this comes after that.
  useEffect(() => {
    if (!toFocus || adding) return
    const target = toFocus.find() as HTMLElement | null
    target?.closest('[data-editor-block]')?.scrollIntoView?.({ block: 'nearest' })
    target?.focus({ preventScroll: true })
  }, [toFocus, adding])
  /** A block's handle; without an id, the button that adds one. */
  const focusHandle = useCallback(
    (id: string | undefined) =>
      focusOn(() =>
        id ? (scroller.current?.querySelector(`[data-handle="${id}"]`) ?? null) : addButton.current,
      ),
    [],
  )
  const focusToolbar = (name: string) =>
    focusOn(
      () =>
        toolbar.current?.querySelector(
          // On a phone the history is in the menu.
          name === 'save'
            ? '[data-toolbar="save"]'
            : `[data-toolbar="${name}"], [data-testid="editor-more"]`,
        ) ?? null,
    )

  // The button that opened the editor is gone with the page it was on.
  useEffect(() => {
    if (focusLost()) addButton.current?.focus({ preventScroll: true })
  }, [])
  // An undo can take away what had the focus.
  // biome-ignore lint/correctness/useExhaustiveDependencies: once for every such change
  useEffect(() => {
    if (history.revision > 0 && focusLost()) focusHandle(selected)
  }, [history.revision])

  const select = useCallback((id: string, open = false) => {
    setSelected(id)
    if (open) {
      setSheet(true)
      requestAnimationFrame(() =>
        panelRef.current
          ?.querySelector<HTMLElement>('input, select, textarea, summary, button')
          ?.focus(),
      )
    }
  }, [])

  const filterFor = (variable: string, blocks: readonly PageBlock[]) => ({
    id: freeId(blocks),
    type: 'filter',
    w: sizeOf('filter')[0],
    h: sizeOf('filter')[1],
    props: { variable },
  })

  const add = ({ type, props, variable, withFilter }: NewBlock) => {
    const [w, h] = sizeOf(type)
    const id = freeId(document.blocks)
    let blocks: PageBlock[] = [
      ...document.blocks,
      { id, type, props, ...freePlace(document.blocks, w, h) },
    ]
    if (variable && withFilter) blocks = insertAbove(blocks, id, filterFor(variable.name, blocks))
    change((current) => ({
      ...current,
      blocks,
      ...(variable && { variables: [...(current.variables ?? []), variable] }),
    }))
    setPanel(undefined)
    setSheet(false)
    setSelected(id)
    focusHandle(id)
  }

  const remove = (id: string) => {
    const order = readingOrder(document.blocks)
    const at = order.findIndex((block) => block.id === id)
    const next = order[at + 1] ?? order[at - 1]
    setRemoved(({ count }) => ({ name: nameOf(id), count: count + 1 }))
    setBlocks(document.blocks.filter((block) => block.id !== id))
    setSheet(false)
    setSelected(undefined)
    focusHandle(next?.id)
  }

  const copy = (id: string) => {
    const copyId = freeId(document.blocks)
    setBlocks(duplicate(document.blocks, id, copyId))
    setSheet(false)
    setSelected(copyId)
    focusHandle(copyId)
  }

  // ------------------------------------------------- what the draft shows

  const settled = useDebouncedValue(document, PAUSE)
  const shownVersion = usePageVersion(page.id, version)
  const old = version === undefined ? undefined : shownVersion.data
  const visit = useDocument(
    page,
    (old?.document as PageDocument | undefined) ?? settled,
    timeZone,
    search,
    onSearch,
  )
  const data = useDraftData(
    page.id,
    (old?.document as PageDocument | undefined) ?? settled,
    visit.set,
    withData,
  )
  const followed = useMemo(() => ({ ...page, document: settled }), [page, settled])
  usePageRealtime(page.baseId, followed, data.data, data.refresh)

  // -------------------------------------------------------------- checks

  const checkKey = ['page-check', page.id, JSON.stringify(settled)]
  const check = useQuery({
    queryKey: checkKey,
    queryFn: () => checkPage(page.id, settled),
    placeholderData: (previous) => previous,
    retry: false,
  })
  const problems = useMemo<readonly PageProblem[]>(
    () =>
      check.isError
        ? [{ code: 'invalid', message: describeError(check.error) }]
        : (check.data ?? []).filter(
            ({ blockId }) => !blockId || document.blocks.some((block) => block.id === blockId),
          ),
    [check.isError, check.error, check.data, document.blocks],
  )
  const general = problems.filter(
    (problem) => !problem.blockId && !problem.path?.startsWith('variables'),
  )
  const showProblem = () => {
    const first = problems.find((problem) => problem.blockId) ?? problems[0]
    if (first?.blockId) {
      setPanel(undefined)
      select(first.blockId, true)
    } else {
      setSelected(undefined)
      setPanel('settings')
      setSheet(true)
    }
  }

  // ---------------------------------------------------- saving, conflicts

  const dirty = !same(draft, saved.draft)
  /** Somebody else saved the page after the draft was begun. */
  const newer = !saving && page.version > saved.page.version ? page : undefined

  const takeTheirs = useCallback((theirs: Page) => {
    dispatch({ type: 'replace', to: draftOf(theirs) })
    setSaved({ page: theirs, draft: draftOf(theirs) })
    setError(undefined)
  }, [])

  // Without changes of one's own there is nothing to decide.
  useEffect(() => {
    if (newer && !dirty) {
      takeTheirs(newer)
      notify(text.editorUpdated, 'info')
    }
  }, [newer, dirty, takeTheirs, notify, text])

  const stored = useCallback(
    (next: Page, now: Draft) => {
      setSaved({ page: next, draft: now })
      queryClient.setQueryData(pageKeys.page(next.id), next)
      void queryClient.invalidateQueries({ queryKey: [...pageKeys.page(next.id), 'versions'] })
    },
    [queryClient],
  )

  const save = async () => {
    if (saving || !dirty || newer) return
    if (!draft.name.trim()) {
      setSelected(undefined)
      setPanel('settings')
      setSheet(true)
      setError(text.editorNeedsName)
      return
    }
    const now = draft
    setSaving(true)
    setError(undefined)
    try {
      const next = await savePage(page.id, {
        baseVersion: saved.page.version,
        ...(now.name !== saved.draft.name && { name: now.name }),
        ...(now.icon !== saved.draft.icon && { icon: now.icon }),
        // The name of a page with problems can be changed all the same.
        ...(!same(now.document, saved.draft.document) && { document: now.document }),
      })
      stored(next, now)
      notify(fill(text.editorSaved, { version: next.version }))
    } catch (problem) {
      if (problem instanceof PageProblemsError) {
        queryClient.setQueryData(
          ['page-check', page.id, JSON.stringify(now.document)],
          problem.list,
        )
        setError(text.editorFixFirst)
      } else if (problem instanceof ApiError && problem.status === 409) {
        // Reading the page again shows what the others changed.
        await queryClient.invalidateQueries({ queryKey: pageKeys.page(page.id), exact: true })
      } else {
        setError(describeError(problem))
      }
    } finally {
      setSaving(false)
    }
  }

  const restore = async (wanted: number) => {
    if (dirty && !window.confirm(text.editorRestoreConfirm)) return
    setSaving(true)
    setError(undefined)
    try {
      const next = await restoreVersion(page.id, wanted)
      dispatch({ type: 'replace', to: draftOf(next) })
      stored(next, draftOf(next))
      setVersion(undefined)
      focusToolbar('history')
      notify(fill(text.editorRestored, { version: wanted }))
    } catch (problem) {
      setError(describeError(problem))
    } finally {
      setSaving(false)
    }
  }

  useBlocker({
    shouldBlockFn: ({ current, next }) =>
      dirty &&
      !(next.pathname === current.pathname && (next.search as PageSearch).edit === 1) &&
      !window.confirm(text.editorLeaveConfirm),
    enableBeforeUnload: () => dirty,
  })

  // ---------------------------------------------------------------- keys

  const keys = useRef({ save, undo: () => {}, redo: () => {} })
  keys.current = {
    save,
    undo: () => dispatch({ type: 'undo' }),
    redo: () => dispatch({ type: 'redo' }),
  }
  useEffect(() => {
    const onKey = (event: globalThis.KeyboardEvent) => {
      if (!(event.ctrlKey || event.metaKey) || event.altKey) return
      const key = event.key.toLowerCase()
      if (key === 's') {
        event.preventDefault()
        void keys.current.save()
        return
      }
      // Text being typed has an undo of its own.
      const target = event.target as HTMLElement | null
      const typing =
        target?.closest?.('textarea, [contenteditable="true"]') ||
        // The panel is a dialog on a small screen; undo works there too.
        (target?.closest?.('dialog') && !panelRef.current?.contains(target)) ||
        (target instanceof HTMLInputElement &&
          !['checkbox', 'radio', 'button'].includes(target.type))
      if (typing) return
      if (key === 'z') {
        event.preventDefault()
        if (event.shiftKey) keys.current.redo()
        else keys.current.undo()
      } else if (key === 'y') {
        event.preventDefault()
        keys.current.redo()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  // -------------------------------------------------------- the controls

  const base = useBase(page.baseId)
  const tables = useTables(page.baseId).data
  const members = useWorkspaceMembers(base.data?.workspaceId).data
  const variables = document.variables ?? none
  const kit = useMemo<EditorKit>(
    () => ({
      baseId: page.baseId,
      tables: tables ?? [],
      users: (members ?? []).map((member) => ({ ...member, name: member.name || member.email })),
      variables,
      addVariable: (variable) =>
        change(
          (current) => ({ ...current, variables: [...(current.variables ?? []), variable] }),
          undefined,
          true,
        ),
      addFilterFor: (variable, blockId) =>
        change((current) => ({
          ...current,
          blocks: insertAbove(current.blocks, blockId, {
            id: freeId(current.blocks),
            type: 'filter',
            w: sizeOf('filter')[0],
            h: sizeOf('filter')[1],
            props: { variable },
          }),
        })),
      isSet: (name) =>
        document.blocks.some(
          ({ props }) =>
            props.variable === name ||
            props.select === name ||
            (props.action as { variable?: unknown } | undefined)?.variable === name,
        ),
    }),
    [page.baseId, tables, members, variables, document.blocks, change],
  )

  const names = namesById(document.blocks, text)
  const nameOf = (id: string) => names.get(id) ?? id
  const block = document.blocks.find((candidate) => candidate.id === selected)
  const canvas = old ? readingOrder(old.document.blocks as PageBlock[]) : document.blocks

  const side = old ? 'history' : block ? 'block' : panel
  const scrolls = useScrolls(scroller, scrolled)
  const closeSide = () => {
    const id = block?.id
    setSelected(undefined)
    setPanel(undefined)
    setVersion(undefined)
    if (id || !panel) focusHandle(id)
    else focusToolbar(panel)
  }
  /** The sheet closes; the block stays selected, and a shown version stays. */
  const closeSheet = () => {
    setSheet(false)
    if (side === 'block') focusHandle(block?.id)
    else setPanel(undefined)
  }
  const openPanel = (name: 'settings' | 'history') => {
    setSelected(undefined)
    if (!compact || name === 'settings') setVersion(undefined)
    setPanel(!compact && panel === name && !block ? undefined : name)
    setSheet(true)
  }
  const showVersion = (wanted: number | undefined) => {
    setVersion(wanted)
    if (compact && wanted !== undefined) {
      setSheet(false)
      toBanner.current = true
    }
  }
  // The banner of the version is there once the version is read.
  const shownOld = old?.version
  useEffect(() => {
    if (shownOld === undefined || !toBanner.current) return
    toBanner.current = false
    window.document.querySelector<HTMLElement>('[data-version-banner] button')?.focus()
  }, [shownOld])
  const undo = () => dispatch({ type: 'undo' })
  const redo = () => dispatch({ type: 'redo' })
  const noUndo = history.past.length === 0 || Boolean(old)
  const noRedo = history.future.length === 0 || Boolean(old)

  const title =
    side === 'block' && block
      ? blockName(text, block.type)
      : side === 'history'
        ? text.editorHistory
        : text.editorSettings

  const content =
    side === 'block' && block ? (
      <div className="space-y-5">
        <BlockForm
          key={`${block.id}:${history.revision}`}
          block={block}
          schema={schemas.get(block.type)}
          revision={history.revision}
          problems={problems.filter((problem) => problem.blockId === block.id)}
          onProps={(props, key) => setBlock(block.id, props, key)}
          onPlace={(rect) => setBlocks(place(document.blocks, block.id, rect), `place:${block.id}`)}
        />
        <BlockActions onDuplicate={() => copy(block.id)} onRemove={() => remove(block.id)} />
      </div>
    ) : side === 'settings' ? (
      <PageSettings
        page={page}
        draft={draft}
        problems={problems.filter((problem) => !problem.blockId)}
        revision={history.revision}
        usedBy={(name) => usersOf(document.blocks, schemas, name).map((user) => nameOf(user.id))}
        onName={(name) =>
          dispatch({ type: 'change', key: 'name', to: (now) => ({ ...now, name }) })
        }
        onIcon={(icon) =>
          dispatch({ type: 'change', key: 'icon', to: (now) => ({ ...now, icon }) })
        }
        onVariables={(next, key) => change((current) => ({ ...current, variables: next }), key)}
        onRename={(from, to) =>
          change((current) => ({
            ...current,
            variables: (current.variables ?? []).map((variable) =>
              variable.name === from ? { ...variable, name: to } : variable,
            ),
            blocks: renameVariable(current.blocks, schemas, from, to),
          }))
        }
      />
    ) : side === 'history' ? (
      <Versions
        pageId={page.id}
        current={saved.page.version}
        shown={version}
        onShow={showVersion}
      />
    ) : (
      <p className="text-sm text-[var(--db-text-muted)]">{text.editorNothingSelected}</p>
    )

  const banners = (
    <>
      {error ? (
        <Banner tone="danger">
          <p>{error}</p>
        </Banner>
      ) : null}
      {general.length > 0 && !old ? (
        <Banner tone="danger">
          {general.map((problem) => (
            <p key={`${problem.code}:${problem.message}`}>{problem.message}</p>
          ))}
        </Banner>
      ) : null}
      {newer && dirty ? (
        <Conflict
          mine={saved.page}
          theirs={newer}
          onTheirs={() => {
            takeTheirs(newer)
            focusHandle(undefined)
          }}
          onMine={() => {
            setSaved({ page: newer, draft: draftOf(newer) })
            focusToolbar('save')
          }}
        />
      ) : null}
      {old ? (
        <Banner tone="info">
          <p>
            <strong>{fill(text.editorVersion, { version: old.version })}</strong>{' '}
            {versionLine(old, text, locale)}
          </p>
          <div data-version-banner className="mt-2 flex flex-wrap gap-2">
            {old.version === saved.page.version ? null : (
              <SoftButton off={saving} onClick={() => void restore(old.version)}>
                {text.editorRestore}
              </SoftButton>
            )}
            <Button
              variant="quiet"
              onClick={() => {
                setVersion(undefined)
                focusToolbar('history')
              }}
            >
              {text.editorBackToDraft}
            </Button>
          </div>
        </Banner>
      ) : null}
    </>
  )

  return (
    <EditorKitContext.Provider value={kit}>
      <div className="flex min-h-0 flex-1 flex-col">
        <div
          ref={toolbar}
          role="toolbar"
          aria-label={text.editorToolbar}
          className="flex shrink-0 flex-wrap items-center gap-1.5 border-b border-[var(--db-border)] bg-[var(--db-surface)] px-3 py-2 max-sm:px-2 max-sm:py-1.5"
        >
          <SoftButton
            ref={addButton}
            off={!kinds || Boolean(old)}
            title={text.editorAddBlock}
            className="max-sm:!size-11 max-sm:justify-center max-sm:!px-0"
            onClick={() => setAdding(true)}
          >
            <Plus size={15} aria-hidden="true" />
            <span className="max-sm:sr-only">{text.editorAddBlock}</span>
          </SoftButton>
          {stacked ? (
            <MenuButton
              label={text.editorMore}
              align="start"
              triggerProps={{
                'aria-label': text.editorMore,
                title: text.editorMore,
                'data-testid': 'editor-more',
                className: `inline-flex size-11 items-center justify-center rounded-md text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] ${focusRing}`,
              }}
              trigger={<MoreHorizontal size={18} aria-hidden="true" />}
              panelClassName="z-50 max-h-[40dvh] min-w-52 overflow-y-auto rounded-lg border border-[var(--db-border)] bg-[var(--db-surface-elevated)] p-1 shadow-lg"
            >
              {(close) => {
                const entry = (
                  Icon: LucideIcon,
                  label: string,
                  run: () => void,
                  disabled = false,
                ) => (
                  <MenuEntry
                    disabled={disabled}
                    className={`flex min-h-11 w-full items-center gap-2 rounded px-2 text-left text-sm hover:bg-[var(--db-surface-hover)] disabled:opacity-50 ${focusRing}`}
                    onClick={() => {
                      close()
                      run()
                    }}
                  >
                    <Icon size={16} aria-hidden="true" />
                    {label}
                  </MenuEntry>
                )
                return (
                  <>
                    {entry(Undo, text.editorUndo, undo, noUndo)}
                    {entry(Redo, text.editorRedo, redo, noRedo)}
                    {entry(Settings, text.editorSettings, () => openPanel('settings'))}
                    {entry(HistoryIcon, text.editorHistory, () => openPanel('history'))}
                    {entry(Sparkles, text.editorAsk, () => setAsking(true))}
                  </>
                )
              }}
            </MenuButton>
          ) : (
            <>
              <IconAction
                Icon={Undo}
                label={text.editorUndo}
                shortcut="Control+Z"
                off={noUndo}
                onClick={undo}
              />
              <IconAction
                Icon={Redo}
                label={text.editorRedo}
                shortcut="Control+Shift+Z"
                off={noRedo}
                onClick={redo}
              />
              <IconAction
                Icon={Settings}
                label={text.editorSettings}
                name="settings"
                pressed={compact ? undefined : side === 'settings'}
                onClick={() => openPanel('settings')}
              />
              <IconAction
                Icon={HistoryIcon}
                label={text.editorHistory}
                name="history"
                pressed={compact ? undefined : side === 'history'}
                onClick={() => openPanel('history')}
              />
              <Button variant="quiet" aria-label={text.editorAsk} onClick={() => setAsking(true)}>
                <Sparkles size={15} aria-hidden="true" />
                <span className="max-lg:hidden">{text.editorAsk}</span>
              </Button>
            </>
          )}
          <div className="ml-auto flex flex-wrap items-center gap-1.5">
            {problems.length > 0 && !old ? (
              <Button variant="quiet" className="!text-[var(--db-danger)]" onClick={showProblem}>
                <TriangleAlert size={14} aria-hidden="true" />
                <span aria-hidden="true" className="sm:hidden">
                  {problems.length}
                </span>
                <span className="max-sm:sr-only">
                  {fill(plural(locale, problems.length, text.editorProblems), {
                    count: problems.length,
                  })}
                </span>
              </Button>
            ) : null}
            <span role="status" className="text-xs text-[var(--db-text-muted)] max-lg:sr-only">
              {saving ? text.editorSaving : dirty ? text.editorUnsaved : ''}
            </span>
            <Button
              variant="quiet"
              title={text.editorDone}
              className="max-sm:!size-11 max-sm:justify-center max-sm:!px-0"
              onClick={onClose}
            >
              <X size={15} aria-hidden="true" className="sm:hidden" />
              <span className="max-sm:sr-only">{text.editorDone}</span>
            </Button>
            <SoftButton
              data-toolbar="save"
              off={!dirty || saving || Boolean(newer) || Boolean(old)}
              aria-keyshortcuts="Control+S"
              className="max-sm:!min-h-11"
              onClick={() => void save()}
            >
              {t.save}
            </SoftButton>
          </div>
        </div>
        <p role="status" className="sr-only">
          {removed.count > 0
            ? `${fill(text.editorRemoved, { name: removed.name })}${removed.count % 2 ? '' : '\u00a0'}`
            : ''}
        </p>
        {/* Never more than a part of the height, so that the page stays in sight. */}
        <div className="max-h-[75%] shrink-0 overflow-y-auto">{banners}</div>
        <div className="flex min-h-0 flex-1">
          {/* An old version or an empty page has nothing to tab to, so the area itself is. */}
          <section
            ref={scroller}
            aria-label={text.editorCanvas}
            tabIndex={scrolls && (old || canvas.length === 0) ? 0 : undefined}
            className={`min-h-0 min-w-0 flex-1 overflow-auto ${focusRing} focus-visible:!-outline-offset-2`}
          >
            <div ref={scrolled}>
              <div className="mx-auto w-full max-w-6xl px-3 py-4 md:px-6 md:py-6">
                <h1 className="mb-4 flex items-center gap-2 break-words text-xl font-semibold">
                  {(old ?? draft).icon ? (
                    <span aria-hidden="true">{(old ?? draft).icon}</span>
                  ) : null}
                  <span className="min-w-0">{(old ?? draft).name}</span>
                </h1>
                {catalogue.isError ? (
                  <div role="alert" className="space-y-2 text-sm">
                    <p>{describeError(catalogue.error)}</p>
                    <Button variant="quiet" onClick={() => void catalogue.refetch()}>
                      {text.pageBlockRetry}
                    </Button>
                  </div>
                ) : canvas.length === 0 ? (
                  <div className="rounded-lg border border-dashed border-[var(--db-control-border)] p-8 text-center text-sm">
                    <p className="font-medium">{text.pageEmpty}</p>
                    {old ? null : (
                      <p className="mt-1 text-[var(--db-text-muted)]">{text.editorEmptyHelp}</p>
                    )}
                  </div>
                ) : (
                  <BlockPageContext.Provider value={visit.context}>
                    <Canvas
                      blocks={canvas}
                      settled={old ? canvas : settled.blocks}
                      selected={old ? undefined : block?.id}
                      problems={problems}
                      resultOf={data.resultOf}
                      failed={data.failed}
                      variables={visit.variables}
                      setVariable={visit.setVariable}
                      refresh={data.refresh}
                      scroller={scroller}
                      stacked={stacked}
                      readOnly={Boolean(old)}
                      onSelect={select}
                      onOpen={compact ? (id) => select(id, true) : undefined}
                      onBlocks={setBlocks}
                      onDuplicate={copy}
                      onRemove={remove}
                    />
                  </BlockPageContext.Provider>
                )}
              </div>
            </div>
          </section>
          {compact ? null : (
            <aside
              aria-label={text.editorPanel}
              onKeyDown={(event) => {
                if (event.key === 'Escape' && side && !event.defaultPrevented) closeSide()
              }}
              className="w-88 shrink-0 overflow-auto border-l border-[var(--db-border)] bg-[var(--db-surface)] p-4"
            >
              {side ? (
                <div className="mb-4 flex items-start justify-between gap-2">
                  <h2 className="min-w-0 text-sm font-semibold">
                    {title}
                    {side === 'block' && block ? (
                      <span className="ml-1.5 text-xs font-normal text-[var(--db-text-muted)]">
                        {block.id}
                      </span>
                    ) : null}
                  </h2>
                  <Button variant="icon" aria-label={text.editorClosePanel} onClick={closeSide}>
                    <X size={15} aria-hidden="true" />
                  </Button>
                </div>
              ) : null}
              <div ref={panelRef}>{content}</div>
            </aside>
          )}
        </div>
      </div>
      {compact ? (
        <Modal
          open={sheet && Boolean(side)}
          // It also says so after it was closed from here.
          onClose={() => sheet && closeSheet()}
          title={side === 'block' && block ? nameOf(block.id) : title}
          closeLabel={text.editorClosePanel}
          placement="right"
        >
          {sheet && side ? (
            <div ref={panelRef}>
              {error ? (
                <p role="alert" className="mb-3 text-sm text-[var(--db-danger)]">
                  {error}
                </p>
              ) : null}
              {content}
            </div>
          ) : null}
        </Modal>
      ) : null}
      <AddBlockDialog
        open={adding}
        catalogue={kinds ?? []}
        onClose={() => setAdding(false)}
        onAdd={add}
      />
      <AskAgentDialog
        open={asking}
        page={page}
        unsaved={dirty}
        onConnect={onConnectAgent}
        onClose={() => setAsking(false)}
      />
    </EditorKitContext.Provider>
  )
}

function IconAction({
  Icon,
  label,
  name,
  shortcut,
  pressed,
  off,
  onClick,
}: {
  Icon: LucideIcon
  label: string
  /** By which the focus comes back to it. */
  name?: string
  shortcut?: string
  pressed?: boolean
  off?: boolean
  onClick: () => void
}) {
  return (
    <SoftButton
      variant="icon"
      data-toolbar={name}
      aria-label={label}
      title={label}
      aria-keyshortcuts={shortcut}
      aria-pressed={pressed}
      off={off}
      className="!size-8 aria-pressed:bg-[var(--db-accent-soft)] max-md:!size-11"
      onClick={onClick}
    >
      <Icon size={16} aria-hidden="true" />
    </SoftButton>
  )
}

function Banner({ tone, children }: { tone: 'danger' | 'info'; children: ReactNode }) {
  return (
    <div
      role={tone === 'danger' ? 'alert' : 'status'}
      className={`shrink-0 border-b px-3 py-2 text-sm ${
        tone === 'danger'
          ? 'border-[var(--db-danger)]/40 bg-[var(--db-danger-soft)]'
          : 'border-[var(--db-border)] bg-[var(--db-accent-soft)]'
      }`}
    >
      {children}
    </div>
  )
}

/** What the version of somebody else changed, and which of the two to keep. */
function Conflict({
  mine,
  theirs,
  onTheirs,
  onMine,
}: {
  /** The version that the draft was made from. */
  mine: Page
  theirs: Page
  onTheirs: () => void
  onMine: () => void
}) {
  const { locale } = useI18n()
  const text = usePageText()
  const detail = usePageVersion(theirs.id, theirs.version)
  const changes = changesOf(mine, theirs, text)
  return (
    <Banner tone="danger">
      <p className="font-semibold">{text.editorConflict}</p>
      <p>
        {fill(text.editorVersion, { version: theirs.version })}
        {detail.data ? ` · ${versionLine(detail.data, text, locale)}` : ''}
      </p>
      <ul className="my-1 list-disc pl-5">
        {changes.map((line) => (
          <li key={line}>{line}</li>
        ))}
      </ul>
      <p className="text-xs">{text.editorConflictHelp}</p>
      <div className="mt-2 flex flex-wrap gap-2">
        <Button onClick={onTheirs}>{text.editorTakeTheirs}</Button>
        <Button variant="quiet" onClick={onMine}>
          {text.editorKeepMine}
        </Button>
      </div>
    </Banner>
  )
}

/** The difference between two versions of a page, in words. */
export function changesOf(
  before: Page,
  after: Page,
  text: ReturnType<typeof usePageText>,
): string[] {
  const named = (page: Page) => {
    const blocks = readingOrder(page.document.blocks)
    const names = namesById(blocks, text)
    return new Map(blocks.map((block) => [block.id, { block, name: names.get(block.id) ?? '' }]))
  }
  const old = named(before)
  const now = named(after)
  const lines: string[] = []
  for (const [id, { block, name }] of now) {
    const was = old.get(id)
    if (!was) lines.push(fill(text.editorChangeAdded, { name }))
    else if (!same(was.block, block)) lines.push(fill(text.editorChangeChanged, { name }))
  }
  for (const [id, { name }] of old) {
    if (!now.has(id)) lines.push(fill(text.editorChangeRemoved, { name }))
  }
  if (before.name !== after.name || before.icon !== after.icon) {
    lines.push(fill(text.editorChangeName, { name: after.name }))
  }
  if (!same(before.document.variables, after.document.variables)) {
    lines.push(text.editorChangeVariables)
  }
  return lines
}
