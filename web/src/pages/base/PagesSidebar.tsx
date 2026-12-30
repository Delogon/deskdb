import { Link, useNavigate, useParams } from '@tanstack/react-router'
import {
  ArrowDown,
  ArrowUp,
  ChevronDown,
  FileText,
  GripVertical,
  Plus,
  TriangleAlert,
} from 'lucide-react'
import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from 'react'
import type { PaletteCommand } from '../../components/CommandPalette'
import { ShellMenu } from '../../components/ShellMenu'
import { useToast } from '../../components/Toast'
import { Button, focusRing } from '../../components/ui'
import { describe as describeError } from '../../lib/api/errors'
import { type PageSummary, usePageList, useReorderPages } from '../../lib/api/pageList'
import { fill } from '../../lib/i18n'
import { type PageMessages, usePageText } from '../../locales/pages'

/** The icon of a page: its own, or a sheet. */
function PageIcon({ icon }: { icon: string }) {
  return icon ? (
    <span aria-hidden="true" className="flex h-4 w-4 shrink-0 items-center justify-center">
      {icon}
    </span>
  ) : (
    <FileText aria-hidden="true" className="h-4 w-4 shrink-0" />
  )
}

/** Who sees a page, when that is not everybody. */
export function accessNote(page: PageSummary, text: PageMessages): string {
  if (page.access === 'draft') return text.pagesDraft
  return page.access === 'roles' ? text.pagesLimited : ''
}

// Loaded when somebody asks for a new page.
const NewPageDialog = lazy(() => import('./NewPageDialog'))

/**
 * Asks what a new page starts as. A blank one is a draft with a heading, opened
 * in the editor. The dialog belongs where `dialog` is rendered.
 */
export function useNewPage(baseId: string) {
  // The template the dialog is opened with, "" for none, undefined when shut.
  const [asking, setAsking] = useState<string>()
  const dialog =
    asking !== undefined ? (
      <Suspense fallback={null}>
        <NewPageDialog baseId={baseId} chosen={asking} onClose={() => setAsking(undefined)} />
      </Suspense>
    ) : null
  return { start: (template = '') => setAsking(template), dialog }
}

/** The pages of a base in its header, beside the tables. */
export function PagesMenu({ baseId, canWrite }: { baseId: string; canWrite: boolean }) {
  const text = usePageText()
  const navigate = useNavigate()
  const activeId = (useParams({ strict: false }) as { pageId?: string }).pageId
  const pages = usePageList(baseId).data ?? []
  const newPage = useNewPage(baseId)
  if (!pages.length && !canWrite) return null
  const active = pages.find((page) => page.id === activeId)
  const icon = 'h-4 w-4'
  return (
    <>
      {newPage.dialog}
      <ShellMenu
        align="start"
        trigger={
          <>
            <FileText aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
            <span className="max-w-32 truncate max-md:sr-only">
              {active?.name ?? text.pagesTitle}
            </span>
            <ChevronDown aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
          </>
        }
        triggerProps={{
          'aria-label': active ? `${text.pagesTitle}: ${active.name}` : text.pagesTitle,
          className: `inline-flex min-h-7 items-center gap-1.5 rounded-md px-2 text-xs font-medium hover:bg-[var(--db-surface-hover)] max-md:min-h-11 ${focusRing} ${active ? 'bg-[var(--db-surface)] text-[var(--db-text)]' : 'text-[var(--db-text-muted)]'}`,
        }}
        sections={[
          {
            id: 'pages',
            label: text.pagesTitle,
            items: pages.map((page) => {
              const note = accessNote(page, text)
              return {
                id: page.id,
                label: note ? `${page.name} · ${note}` : page.name,
                icon: <PageIcon icon={page.icon} />,
                radio: true,
                checked: page.id === activeId,
                onSelect: () =>
                  void navigate({
                    to: '/bases/$baseId/pages/$pageId',
                    params: { baseId, pageId: page.id },
                  }),
              }
            }),
          },
          {
            id: 'actions',
            items: [
              ...(canWrite
                ? [
                    {
                      id: 'new',
                      label: text.pagesNew,
                      icon: <Plus className={icon} />,
                      onSelect: () => newPage.start(),
                    },
                  ]
                : []),
              {
                id: 'all',
                label: text.pagesAll,
                icon: <FileText className={icon} />,
                onSelect: () => void navigate({ to: '/bases/$baseId', params: { baseId } }),
              },
            ],
          },
        ]}
      />
    </>
  )
}

/**
 * The pages of a base on its overview: what needs attention, the list in its
 * order, which people who may change pages drag or move with the arrows.
 */
export function PagesSection({ baseId, canWrite }: { baseId: string; canWrite: boolean }) {
  const text = usePageText()
  const headingId = useId()
  const attentionId = useId()
  const query = usePageList(baseId, true)
  const reorder = useReorderPages(baseId)
  const newPage = useNewPage(baseId)
  const { notify } = useToast()
  const [dragged, setDragged] = useState<string>()
  const [said, setSaid] = useState('')
  const pages = query.data ?? []
  const drifted = pages.filter((page) => page.problems?.length)
  const sortable = canWrite && pages.length > 1 && pages.every((page) => page.canEdit)

  // A row that moves takes its arrow out of the document for a moment, and the
  // focus with it: put it back once the new order stands.
  const list = useRef<HTMLOListElement>(null)
  const pressed = useRef<string>(undefined)
  const order = pages.map((page) => page.id).join()
  useLayoutEffect(() => {
    if (!pressed.current || !order) return
    list.current?.querySelector<HTMLElement>(`[data-move="${pressed.current}"]`)?.focus()
    pressed.current = undefined
  }, [order])
  if (!pages.length && !canWrite) return null
  const press = (id: string, to: number, arrow: 'up' | 'down') => {
    if (to < 0 || to >= pages.length) return
    pressed.current = `${arrow}:${id}`
    moveTo(id, to)
  }

  const moveTo = (id: string, to: number) => {
    const page = pages.find((p) => p.id === id)
    if (!page || to < 0 || to >= pages.length || pages[to]?.id === id) return
    const ids = pages.map((p) => p.id).filter((other) => other !== id)
    ids.splice(to, 0, id)
    setSaid(fill(text.pagesMoved, { name: page.name, place: to + 1, count: pages.length }))
    reorder.mutate(ids, { onError: (error) => notify(describeError(error), 'error') })
  }

  return (
    <section aria-labelledby={headingId} className="mt-8">
      <div className="mb-3 flex items-center justify-between gap-3">
        <h2 id={headingId} className="text-sm font-semibold text-[var(--db-text)]">
          {text.pagesTitle}
        </h2>
        {canWrite ? (
          <Button variant="quiet" onClick={() => newPage.start()}>
            <Plus aria-hidden="true" className="mr-1 inline h-4 w-4" />
            {text.pagesNew}
          </Button>
        ) : null}
      </div>

      {drifted.length ? (
        <section
          aria-labelledby={attentionId}
          className="mb-3 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface)] p-3"
        >
          <h3 id={attentionId} className="flex items-center gap-2 text-sm font-semibold">
            <TriangleAlert aria-hidden="true" className="h-4 w-4 text-[var(--db-danger)]" />
            {text.pagesAttention}
          </h3>
          <ul className="mt-2 space-y-2 text-sm">
            {drifted.map((page) => (
              <li key={page.id} className="break-words">
                <Link
                  to="/bases/$baseId/pages/$pageId"
                  params={{ baseId, pageId: page.id }}
                  className={`rounded font-medium text-[var(--db-accent)] hover:underline ${focusRing}`}
                >
                  {page.name}
                </Link>
                <ul className="text-xs text-[var(--db-text-muted)]">
                  {[...new Set(page.problems?.map((problem) => problem.message))].map((message) => (
                    <li key={message}>{message}</li>
                  ))}
                </ul>
              </li>
            ))}
          </ul>
        </section>
      ) : null}

      {query.error ? (
        <p role="alert" className="text-sm text-[var(--db-danger)]">
          {describeError(query.error)}
        </p>
      ) : pages.length === 0 ? (
        query.isPending ? null : (
          <p className="text-sm text-[var(--db-text-muted)]">{text.pagesNone}</p>
        )
      ) : (
        <ol
          ref={list}
          className="divide-y divide-[var(--db-border-subtle)] rounded-xl border border-[var(--db-border)] bg-[var(--db-surface)]"
        >
          {pages.map((page, index) => {
            const note = accessNote(page, text)
            return (
              <li
                key={page.id}
                draggable={sortable}
                onDragStart={(event) => {
                  event.dataTransfer?.setData('text/plain', page.name)
                  setDragged(page.id)
                }}
                onDragEnd={() => setDragged(undefined)}
                onDragOver={(event) => {
                  if (dragged) event.preventDefault()
                }}
                onDrop={(event) => {
                  event.preventDefault()
                  if (dragged) moveTo(dragged, index)
                }}
                className="flex items-center gap-2 px-3 py-1.5"
              >
                {sortable ? (
                  <GripVertical
                    aria-hidden="true"
                    className="h-4 w-4 shrink-0 cursor-grab text-[var(--db-text-muted)] max-sm:hidden"
                  />
                ) : null}
                <Link
                  to="/bases/$baseId/pages/$pageId"
                  params={{ baseId, pageId: page.id }}
                  draggable={false}
                  className={`flex min-h-9 min-w-0 flex-1 items-center gap-2 rounded text-sm font-medium hover:text-[var(--db-accent)] max-sm:min-h-11 ${focusRing}`}
                >
                  <PageIcon icon={page.icon} />
                  <span className="min-w-0 break-words">{page.name}</span>
                </Link>
                {note ? (
                  <span className="shrink-0 rounded-md bg-[var(--db-surface-muted)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--db-text-muted)]">
                    {note}
                  </span>
                ) : null}
                {sortable ? (
                  <span className="flex shrink-0">
                    <Button
                      variant="icon"
                      aria-label={fill(text.pagesMoveUp, { name: page.name })}
                      data-move={`up:${page.id}`}
                      aria-disabled={index === 0}
                      className="aria-disabled:opacity-40"
                      onClick={() => press(page.id, index - 1, 'up')}
                    >
                      <ArrowUp aria-hidden="true" className="h-4 w-4" />
                    </Button>
                    <Button
                      variant="icon"
                      aria-label={fill(text.pagesMoveDown, { name: page.name })}
                      data-move={`down:${page.id}`}
                      aria-disabled={index === pages.length - 1}
                      className="aria-disabled:opacity-40"
                      onClick={() => press(page.id, index + 1, 'down')}
                    >
                      <ArrowDown aria-hidden="true" className="h-4 w-4" />
                    </Button>
                  </span>
                ) : null}
              </li>
            )
          })}
        </ol>
      )}
      <output className="sr-only">{said}</output>
      {newPage.dialog}
    </section>
  )
}

/** The pages of a base as entries of the command palette. */
export function usePageCommands(baseId: string): PaletteCommand[] {
  const text = usePageText()
  const navigate = useNavigate()
  const pages = usePageList(baseId).data
  const open = useCallback(
    (pageId: string) =>
      void navigate({ to: '/bases/$baseId/pages/$pageId', params: { baseId, pageId } }),
    [navigate, baseId],
  )
  return (pages ?? []).map((page) => ({
    id: `page:${page.id}`,
    label: page.icon ? `${page.icon} ${page.name}` : page.name,
    group: text.pagesTitle,
    onSelect: () => open(page.id),
  }))
}

/** Hands the page commands to the palette, which loads this when it opens. */
export function PageCommands({
  baseId,
  onCommands,
}: {
  baseId: string
  onCommands: (commands: PaletteCommand[]) => void
}) {
  const commands = usePageCommands(baseId)
  const signature = JSON.stringify(commands.map((c) => [c.id, c.label, c.group]))
  // biome-ignore lint/correctness/useExhaustiveDependencies: the signature says when the commands changed
  useEffect(() => onCommands(commands), [signature, onCommands])
  return null
}
