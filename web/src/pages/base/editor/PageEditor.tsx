// The page editor: the page on its grid, a side panel for what is selected,
// and one save that writes one version. Loaded when somebody opens it.
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useBlocker } from '@tanstack/react-router'
import {
  History as HistoryIcon,
  type LucideIcon,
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
import { useToast } from '../../../components/Toast'
import { Button } from '../../../components/ui'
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
import { usePageText } from '../../../locales/pages'
import { BlockPageContext } from '../blocks/context'
import { blockNames, readingOrder, useDocument } from '../PageBody'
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
import { duplicate, freeId, freePlace, insertAbove, place } from './grid'
import { type Draft, historyReducer, startHistory } from './history'
import { PageSettings } from './PageSettings'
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
  const panelRef = useRef<HTMLElement>(null)
  const addButton = useRef<HTMLButtonElement>(null)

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

  /** Which block's handle gets the focus; without an id, the button that adds one. */
  const [toFocus, focusHandle] = useReducer(
    (_: { id?: string } | undefined, id: string | undefined) => ({ id }),
    undefined,
  )
  // A dialog gives the focus back when it closes, so this comes after that.
  useEffect(() => {
    if (!toFocus || adding) return
    const handle = toFocus.id
      ? scroller.current?.querySelector<HTMLElement>(`[data-handle="${toFocus.id}"]`)
      : addButton.current
    handle?.closest('[data-editor-block]')?.scrollIntoView?.({ block: 'nearest' })
    handle?.focus({ preventScroll: true })
  }, [toFocus, adding])

  const select = useCallback((id: string, open = false) => {
    setSelected(id)
    if (open) {
      requestAnimationFrame(() =>
        panelRef.current?.querySelector<HTMLElement>('input, select, textarea, button')?.focus(),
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
    setSelected(id)
    focusHandle(id)
  }

  const remove = (id: string) => {
    const order = readingOrder(document.blocks)
    const at = order.findIndex((block) => block.id === id)
    const next = order[at + 1] ?? order[at - 1]
    setBlocks(document.blocks.filter((block) => block.id !== id))
    setSelected(undefined)
    focusHandle(next?.id)
  }

  const copy = (id: string) => {
    const copyId = freeId(document.blocks)
    setBlocks(duplicate(document.blocks, id, copyId))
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
        target?.closest?.('textarea, [contenteditable="true"], dialog') ||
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

  const inOrder = readingOrder(document.blocks)
  const names = blockNames(inOrder, text)
  const nameOf = (id: string) => names[inOrder.findIndex((block) => block.id === id)] ?? id
  const block = document.blocks.find((candidate) => candidate.id === selected)
  const canvas = old ? readingOrder(old.document.blocks as PageBlock[]) : document.blocks

  const side = old ? 'history' : block ? 'block' : panel
  const closeSide = () => {
    const id = block?.id
    setSelected(undefined)
    setPanel(undefined)
    setVersion(undefined)
    focusHandle(id)
  }

  return (
    <EditorKitContext.Provider value={kit}>
      <div className="flex min-h-0 flex-1 flex-col">
        <div
          role="toolbar"
          aria-label={text.editorToolbar}
          className="flex shrink-0 flex-wrap items-center gap-1.5 border-b border-[var(--db-border)] bg-[var(--db-surface)] px-3 py-2"
        >
          <Button ref={addButton} disabled={!kinds || Boolean(old)} onClick={() => setAdding(true)}>
            <Plus size={15} aria-hidden="true" />
            {text.editorAddBlock}
          </Button>
          <IconAction
            Icon={Undo}
            label={text.editorUndo}
            shortcut="Control+Z"
            disabled={history.past.length === 0 || Boolean(old)}
            onClick={() => dispatch({ type: 'undo' })}
          />
          <IconAction
            Icon={Redo}
            label={text.editorRedo}
            shortcut="Control+Shift+Z"
            disabled={history.future.length === 0 || Boolean(old)}
            onClick={() => dispatch({ type: 'redo' })}
          />
          <IconAction
            Icon={Settings}
            label={text.editorSettings}
            pressed={side === 'settings'}
            onClick={() => {
              setSelected(undefined)
              setVersion(undefined)
              setPanel(panel === 'settings' && !block ? undefined : 'settings')
            }}
          />
          <IconAction
            Icon={HistoryIcon}
            label={text.editorHistory}
            pressed={side === 'history'}
            onClick={() => {
              setSelected(undefined)
              setVersion(undefined)
              setPanel(panel === 'history' && !block ? undefined : 'history')
            }}
          />
          <Button variant="quiet" aria-label={text.editorAsk} onClick={() => setAsking(true)}>
            <Sparkles size={15} aria-hidden="true" />
            <span className="max-lg:hidden">{text.editorAsk}</span>
          </Button>
          <div className="ml-auto flex flex-wrap items-center gap-1.5">
            {problems.length > 0 && !old ? (
              <Button variant="quiet" className="!text-[var(--db-danger)]" onClick={showProblem}>
                <TriangleAlert size={14} aria-hidden="true" />
                {fill(plural(locale, problems.length, text.editorProblems), {
                  count: problems.length,
                })}
              </Button>
            ) : null}
            <span role="status" className="text-xs text-[var(--db-text-muted)]">
              {saving ? text.editorSaving : dirty ? text.editorUnsaved : ''}
            </span>
            <Button variant="quiet" onClick={onClose}>
              {text.editorDone}
            </Button>
            <Button
              disabled={!dirty || saving || Boolean(newer) || Boolean(old)}
              aria-keyshortcuts="Control+S"
              onClick={() => void save()}
            >
              {t.save}
            </Button>
          </div>
        </div>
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
            onTheirs={() => takeTheirs(newer)}
            onMine={() => setSaved({ page: newer, draft: draftOf(newer) })}
          />
        ) : null}
        {old ? (
          <Banner tone="info">
            <p>
              <strong>{fill(text.editorVersion, { version: old.version })}</strong>{' '}
              {versionLine(old, text, locale)}
            </p>
            <div className="mt-2 flex flex-wrap gap-2">
              {old.version === saved.page.version ? null : (
                <Button disabled={saving} onClick={() => void restore(old.version)}>
                  {text.editorRestore}
                </Button>
              )}
              <Button variant="quiet" onClick={() => setVersion(undefined)}>
                {text.editorBackToDraft}
              </Button>
            </div>
          </Banner>
        ) : null}
        <div className="flex min-h-0 flex-1 max-lg:flex-col">
          <div ref={scroller} className="min-h-0 min-w-0 flex-1 overflow-auto">
            <div className="mx-auto w-full max-w-6xl px-3 py-4 md:px-6 md:py-6">
              <h1 className="mb-4 flex items-center gap-2 break-words text-xl font-semibold">
                {(old ?? draft).icon ? <span aria-hidden="true">{(old ?? draft).icon}</span> : null}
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
                    onBlocks={setBlocks}
                    onDuplicate={copy}
                    onRemove={remove}
                  />
                </BlockPageContext.Provider>
              )}
            </div>
          </div>
          <aside
            ref={panelRef}
            aria-label={text.editorPanel}
            onKeyDown={(event) => {
              if (event.key === 'Escape' && side && !event.defaultPrevented) closeSide()
            }}
            className={`shrink-0 overflow-auto border-[var(--db-border)] bg-[var(--db-surface)] p-4 max-lg:h-[45%] max-lg:border-t lg:w-88 lg:border-l ${side ? '' : 'max-lg:hidden'}`}
          >
            {side ? (
              <div className="mb-4 flex items-start justify-between gap-2">
                <h2 className="min-w-0 text-sm font-semibold">
                  {side === 'block' && block
                    ? blockName(text, block.type)
                    : side === 'history'
                      ? text.editorHistory
                      : text.editorSettings}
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
            {side === 'block' && block ? (
              <div className="space-y-5">
                <BlockForm
                  key={`${block.id}:${history.revision}`}
                  block={block}
                  schema={schemas.get(block.type)}
                  revision={history.revision}
                  problems={problems.filter((problem) => problem.blockId === block.id)}
                  onProps={(props, key) => setBlock(block.id, props, key)}
                  onPlace={(rect) =>
                    setBlocks(place(document.blocks, block.id, rect), `place:${block.id}`)
                  }
                />
                <BlockActions
                  onDuplicate={() => copy(block.id)}
                  onRemove={() => remove(block.id)}
                />
              </div>
            ) : side === 'settings' ? (
              <PageSettings
                page={page}
                draft={draft}
                problems={problems.filter((problem) => !problem.blockId)}
                revision={history.revision}
                usedBy={(name) =>
                  usersOf(document.blocks, schemas, name).map((user) => nameOf(user.id))
                }
                onName={(name) =>
                  dispatch({ type: 'change', key: 'name', to: (now) => ({ ...now, name }) })
                }
                onIcon={(icon) =>
                  dispatch({ type: 'change', key: 'icon', to: (now) => ({ ...now, icon }) })
                }
                onVariables={(next, key) =>
                  change((current) => ({ ...current, variables: next }), key)
                }
                onRename={(from, to) =>
                  change((current) => ({
                    ...current,
                    variables: (current.variables ?? []).map((variable) =>
                      variable.name === from ? { ...variable, name: to } : variable,
                    ),
                    blocks: renameVariable(current.blocks, schemas, from, to),
                  }))
                }
                onAccess={(next) => queryClient.setQueryData(pageKeys.page(next.id), next)}
              />
            ) : side === 'history' ? (
              <Versions
                pageId={page.id}
                current={saved.page.version}
                shown={version}
                onShow={setVersion}
              />
            ) : (
              <p className="text-sm text-[var(--db-text-muted)]">{text.editorNothingSelected}</p>
            )}
          </aside>
        </div>
      </div>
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
  shortcut,
  pressed,
  disabled,
  onClick,
}: {
  Icon: LucideIcon
  label: string
  shortcut?: string
  pressed?: boolean
  disabled?: boolean
  onClick: () => void
}) {
  return (
    <Button
      variant="icon"
      aria-label={label}
      title={label}
      aria-keyshortcuts={shortcut}
      aria-pressed={pressed}
      disabled={disabled}
      className="!size-8 aria-pressed:bg-[var(--db-accent-soft)] max-md:!size-11"
      onClick={onClick}
    >
      <Icon size={16} aria-hidden="true" />
    </Button>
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
    const names = blockNames(blocks, text)
    return new Map(blocks.map((block, index) => [block.id, { block, name: names[index] ?? '' }]))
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
