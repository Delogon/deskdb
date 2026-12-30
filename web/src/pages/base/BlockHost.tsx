// One block of a page: its landmark, its loading and error states, and what a
// person who may edit the page is told about it.
import { TriangleAlert } from 'lucide-react'
import { Component, type CSSProperties, type ReactNode, Suspense } from 'react'
import { Button } from '../../components/ui'
import type { BlockResult, PageBlock, PageProblem } from '../../lib/api/pages'
import { useI18n } from '../../lib/i18n'
import { usePageText } from '../../locales/pages'
import { useBlockPage } from './blocks/context'
import { blockComponent, forgetBlockComponent } from './blocks/registry'
import type { BlockComponentProps, VariableValues } from './blocks/types'

/** A row of the grid and the gap between rows, in pixels. */
const ROW = 48
const GAP = 12

function Notice({ children, onRetry }: { children: ReactNode; onRetry?: () => void }) {
  const text = usePageText()
  return (
    <div className="flex min-h-[var(--height)] flex-1 flex-col items-center justify-center gap-2 rounded-lg border border-dashed border-[var(--db-border)] px-3 py-1 text-center text-sm text-[var(--db-text-muted)]">
      <p>{children}</p>
      {onRetry ? (
        <Button variant="quiet" onClick={onRetry}>
          {text.pageBlockRetry}
        </Button>
      ) : null}
    </div>
  )
}

/** Keeps a block that throws, or whose code does not load, from blanking the page. */
class BlockBoundary extends Component<
  { fallback: (retry: () => void) => ReactNode; onRetry: () => void; children: ReactNode },
  { failed: boolean }
> {
  override state = { failed: false }
  static getDerivedStateFromError() {
    return { failed: true }
  }
  override render() {
    if (!this.state.failed) return this.props.children
    return this.props.fallback(() => {
      this.props.onRetry()
      this.setState({ failed: false })
    })
  }
}

export interface BlockHostProps {
  block: PageBlock
  /** The name of the block's landmark, unique on the page. */
  name: string
  result: BlockResult | undefined
  /** The page's data could not be read at all. */
  dataFailed: boolean
  variables: VariableValues
  setVariable: BlockComponentProps['setVariable']
  refresh: (blockIds: string[]) => void
  canEdit: boolean
  problems: readonly PageProblem[]
}

export function BlockHost({
  block,
  name,
  result,
  dataFailed,
  variables,
  setVariable,
  refresh,
  canEdit,
  problems,
}: BlockHostProps) {
  const { t } = useI18n()
  const text = usePageText()
  const Block = blockComponent(block.type)
  // Records and numbers that answer other values than the page has now are
  // shown as old. The controls stay as they are.
  const { stale } = useBlockPage()
  const old = stale && result && !['filter', 'form', 'button'].includes(block.type)
  const retry = () => refresh([block.id])
  const loading = <Notice>{t.loading}</Notice>

  let body: ReactNode
  if (result && !result.ok) {
    // Says nothing about what the block would have shown.
    body =
      result.code === 'not_available' ? (
        <Notice>{text.pageNotAvailable}</Notice>
      ) : (
        <Notice onRetry={retry}>
          {result.code === 'timeout' ? text.pageBlockTimeout : text.pageBlockBroken}
        </Notice>
      )
  } else if (!Block) {
    body = <Notice>{text.pageBlockUnknown}</Notice>
  } else {
    body = (
      <BlockBoundary
        onRetry={() => forgetBlockComponent(block.type)}
        fallback={(again) => <Notice onRetry={again}>{text.pageBlockBroken}</Notice>}
      >
        <Suspense fallback={loading}>
          <Block
            block={block}
            name={name}
            props={block.props}
            result={result}
            variables={variables}
            setVariable={setVariable}
            refresh={retry}
            canEdit={canEdit}
            pending={dataFailed ? <Notice onRetry={retry}>{text.pageBlockBroken}</Notice> : loading}
          />
        </Suspense>
      </BlockBoundary>
    )
  }

  const style = {
    '--column': `${block.x + 1} / span ${block.w}`,
    '--row': `${block.y + 1} / span ${block.h}`,
    '--height': `${block.h * ROW + (block.h - 1) * GAP}px`,
  } as CSSProperties
  const className = `flex min-w-0 flex-col gap-2 md:[grid-column:var(--column)] md:[grid-row:var(--row)] ${
    old ? 'opacity-60 transition-opacity delay-200' : ''
  }`
  const content = (
    <>
      {canEdit && problems.length > 0 ? (
        <div
          role="note"
          className="flex gap-2 rounded-lg border border-[var(--db-warning)]/40 bg-[var(--db-surface)] px-3 py-2 text-xs"
        >
          <TriangleAlert
            aria-hidden="true"
            className="mt-0.5 h-3.5 w-3.5 shrink-0 text-[var(--db-warning)]"
          />
          <div className="min-w-0 break-words">
            <p className="font-semibold">{text.pageDrift}</p>
            <ul>
              {problems.map((problem) => (
                <li key={`${problem.path}:${problem.code}:${problem.message}`}>
                  {problem.message}
                </li>
              ))}
            </ul>
          </div>
        </div>
      ) : null}
      {body}
    </>
  )
  // A line between two parts is no part of its own.
  return block.type === 'divider' ? (
    <div data-block={block.id} style={style} className={className}>
      {content}
    </div>
  ) : (
    <section
      data-block={block.id}
      aria-label={name}
      aria-busy={old || undefined}
      style={style}
      className={className}
    >
      {content}
    </section>
  )
}
