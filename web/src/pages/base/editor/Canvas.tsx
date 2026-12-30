// The page on its grid while it is edited: every block with an outline and a
// handle, moved and resized with the pointer or the keyboard. Rows have a
// fixed height here, so that what is dragged does not change where it goes.
import { Copy, GripVertical, SlidersHorizontal, Trash2, TriangleAlert } from 'lucide-react'
import {
  type CSSProperties,
  type KeyboardEvent,
  type PointerEvent,
  type RefObject,
  useId,
  useMemo,
  useRef,
  useState,
} from 'react'
import { focusRing } from '../../../components/ui'
import type { BlockResult, PageBlock, PageProblem } from '../../../lib/api/pages'
import { fill } from '../../../lib/i18n'
import { usePageText } from '../../../locales/pages'
import { BlockHost } from '../BlockHost'
import type { VariableValues } from '../blocks/types'
import { readingOrder } from '../PageBody'
import { blockName } from './AddBlockDialog'
import { bottom, COLUMNS, grow, place, step } from './grid'
import { namesById } from './names'

/** A row and the gap after it, in pixels, as BlockHost has them. */
const ROW = 60
const GAP = 12
/** How far the pointer goes before a press is a drag. */
const SLACK = 4
/** Near the edge of what scrolls, a drag scrolls it. */
const EDGE = 40

interface Drag {
  id: string
  mode: 'move' | 'size'
  start: readonly PageBlock[]
  x: number
  y: number
  scroll: number
  active: boolean
}

export interface CanvasProps {
  blocks: readonly PageBlock[]
  /** The blocks as their data was read; the place comes from `blocks`. */
  settled: readonly PageBlock[]
  selected: string | undefined
  problems: readonly PageProblem[]
  resultOf: (id: string) => BlockResult | undefined
  failed: boolean
  variables: VariableValues
  setVariable: (name: string, value: unknown) => void
  refresh: () => void
  /** What scrolls the page. */
  scroller: RefObject<HTMLElement | null>
  /** Below one column per block, as the page is shown on a phone. */
  stacked: boolean
  /** Only shows: an older version. */
  readOnly?: boolean
  onSelect: (id: string, open?: boolean) => void
  /** Opens the properties, where the panel does not show by itself. */
  onOpen?: (id: string) => void
  onBlocks: (blocks: PageBlock[], key?: string) => void
  onDuplicate: (id: string) => void
  onRemove: (id: string) => void
}

export function Canvas({
  blocks,
  settled,
  selected,
  problems,
  resultOf,
  failed,
  variables,
  setVariable,
  refresh,
  scroller,
  stacked,
  readOnly = false,
  onSelect,
  onOpen,
  onBlocks,
  onDuplicate,
  onRemove,
}: CanvasProps) {
  const text = usePageText()
  const help = useId()
  const grid = useRef<HTMLDivElement>(null)
  const drag = useRef<Drag | null>(null)
  const scrolling = useRef<ReturnType<typeof setInterval>>(undefined)
  /** Where the blocks are while one is dragged. */
  const [live, setLive] = useState<PageBlock[]>()
  const [said, setSaid] = useState('')
  const shown = readingOrder(live ?? blocks)
  const names = namesById(shown, text)
  const contents = useMemo(() => new Map(settled.map((block) => [block.id, block])), [settled])

  const say = (id: string, next: readonly PageBlock[]) => {
    const block = next.find((candidate) => candidate.id === id)
    if (!block) return
    setSaid(
      fill(text.editorPlaced, {
        name: names.get(id) ?? id,
        column: block.x + 1,
        row: block.y + 1,
        width: block.w,
        height: block.h,
      }),
    )
  }

  const follow = (x: number, y: number) => {
    const at = drag.current
    if (!at || !grid.current) return
    const down = y - at.y + (scroller.current?.scrollTop ?? 0) - at.scroll
    const across = x - at.x
    if (!at.active) {
      if (Math.hypot(across, down) < SLACK) return
      at.active = true
    }
    const column = (grid.current.clientWidth + GAP) / COLUMNS
    const dx = Math.round(across / column)
    const dy = Math.round(down / ROW)
    const block = at.start.find((candidate) => candidate.id === at.id)
    if (!block) return
    setLive(
      at.mode === 'move'
        ? place(at.start, at.id, { ...block, x: block.x + dx, y: block.y + dy })
        : grow(at.start, at.id, dx, dy),
    )
  }

  const stop = () => {
    clearInterval(scrolling.current)
    drag.current = null
    setLive(undefined)
  }

  const pointer = (id: string, mode: Drag['mode'], handle = true) => ({
    onPointerDown: (event: PointerEvent<HTMLElement>) => {
      // A finger on the block itself scrolls the page; the handle moves it.
      if (event.button !== 0 || stacked || (!handle && event.pointerType === 'touch')) return
      event.stopPropagation()
      event.currentTarget.setPointerCapture?.(event.pointerId)
      drag.current = {
        id,
        mode,
        start: blocks,
        x: event.clientX,
        y: event.clientY,
        scroll: scroller.current?.scrollTop ?? 0,
        active: false,
      }
    },
    onPointerMove: (event: PointerEvent<HTMLElement>) => {
      if (!drag.current) return
      const { clientX, clientY } = event
      follow(clientX, clientY)
      clearInterval(scrolling.current)
      const box = scroller.current
      if (!box || !drag.current.active) return
      const frame = box.getBoundingClientRect()
      const speed = clientY > frame.bottom - EDGE ? 12 : clientY < frame.top + EDGE ? -12 : 0
      if (speed === 0) return
      scrolling.current = setInterval(() => {
        box.scrollTop += speed
        follow(clientX, clientY)
      }, 30)
    },
    onPointerUp: () => {
      const at = drag.current
      if (!at) return
      if (at.active && live) {
        onBlocks(live)
        say(at.id, live)
      }
      stop()
      onSelect(at.id)
    },
    onPointerCancel: stop,
  })

  const onKeyDown = (event: KeyboardEvent<HTMLElement>, id: string) => {
    if (event.key === 'Escape' && drag.current) {
      event.preventDefault()
      event.stopPropagation()
      stop()
      return
    }
    if (event.ctrlKey || event.metaKey || event.altKey) return
    const arrows: Record<string, [number, number]> = {
      ArrowLeft: [-1, 0],
      ArrowRight: [1, 0],
      ArrowUp: [0, -1],
      ArrowDown: [0, 1],
    }
    const arrow = arrows[event.key]
    if (arrow) {
      event.preventDefault()
      const next = (event.shiftKey ? grow : step)(blocks, id, arrow[0], arrow[1])
      onSelect(id)
      onBlocks(next, `place:${id}`)
      say(id, next)
    } else if (event.key === 'Delete' || event.key === 'Backspace') {
      event.preventDefault()
      onRemove(id)
    }
  }

  const rows = bottom(shown)
  return (
    <>
      <p id={help} hidden>
        {text.editorHandleHelp}
      </p>
      <p role="status" aria-live="polite" className="sr-only">
        {said}
      </p>
      <div
        ref={grid}
        className={stacked ? 'flex flex-col gap-3' : 'grid grid-cols-12 gap-3'}
        style={
          stacked ? undefined : { gridTemplateRows: `repeat(${rows + (readOnly ? 0 : 3)}, 48px)` }
        }
      >
        {shown.map((block) => {
          const name = names.get(block.id) ?? block.id
          const content = { ...(contents.get(block.id) ?? block), ...placeOf(block) }
          const result = resultOf(block.id)
          const mine = problems.filter((problem) => problem.blockId === block.id)
          const isSelected = selected === block.id
          // A filter works while the page is edited, so that the others can be
          // seen with a value. Nothing else reacts: a button would really act.
          const works = block.type === 'filter' && !readOnly
          const style = {
            gridColumn: `${block.x + 1} / span ${block.w}`,
            gridRow: `${block.y + 1} / span ${block.h}`,
            minHeight: stacked ? block.h * ROW - GAP : undefined,
          } as CSSProperties
          return (
            // biome-ignore lint/a11y/useSemanticElements: a fieldset is for the controls of a form
            <div
              key={block.id}
              role="group"
              aria-label={name}
              data-editor-block={block.id}
              style={style}
              className={`group/block relative min-w-0 rounded-lg outline-offset-2 focus-within:z-20 ${
                readOnly
                  ? ''
                  : isSelected
                    ? 'z-10 outline-2 outline-[var(--db-accent)]'
                    : 'outline-1 outline-dashed outline-[var(--db-control-border)] hover:outline-[var(--db-accent)]'
              }`}
            >
              {/* The handle does the same for the keyboard. */}
              {/* biome-ignore lint/a11y/noStaticElementInteractions: see above */}
              {/* biome-ignore lint/a11y/useKeyWithClickEvents: see above */}
              <div
                {...(readOnly || works ? {} : pointer(block.id, 'move', false))}
                onClick={readOnly ? undefined : () => onSelect(block.id)}
                className={`flex h-full min-h-[inherit] flex-col rounded-lg ${
                  // The choices of a filter open over the blocks below.
                  works ? '' : readOnly ? 'overflow-hidden' : 'cursor-grab overflow-hidden'
                }`}
              >
                <div inert={!works} className="flex min-h-0 flex-1 flex-col *:flex-1">
                  {result && !result.ok && result.code === 'invalid' ? (
                    <p className="flex items-center justify-center overflow-hidden rounded-lg border border-dashed border-[var(--db-border)] px-10 text-center text-sm text-[var(--db-text-muted)]">
                      {text.editorUnfinished}
                    </p>
                  ) : (
                    <BlockHost
                      key={JSON.stringify([content.type, content.props])}
                      block={content}
                      name={name}
                      result={result}
                      dataFailed={failed}
                      variables={variables}
                      setVariable={setVariable}
                      refresh={refresh}
                      canEdit
                      problems={[]}
                    />
                  )}
                </div>
              </div>
              {readOnly ? null : (
                <>
                  <div className="absolute top-1 right-1 flex items-center rounded-md border border-[var(--db-border)] bg-[var(--db-surface-elevated)] shadow-sm">
                    {mine.length > 0 ? (
                      <TriangleAlert
                        size={14}
                        aria-label={text.editorHasProblem}
                        className="mx-1.5 text-[var(--db-danger)]"
                      />
                    ) : null}
                    <button
                      type="button"
                      data-handle={block.id}
                      aria-label={fill(text.editorHandle, {
                        name,
                        type: blockName(text, block.type),
                      })}
                      aria-describedby={help}
                      aria-pressed={isSelected}
                      {...pointer(block.id, 'move')}
                      onClick={(event) => {
                        // A press with the pointer was handled when it ended.
                        if (event.detail === 0 || stacked) onSelect(block.id, true)
                      }}
                      onKeyDown={(event) => onKeyDown(event, block.id)}
                      className={`inline-flex size-7 cursor-grab touch-none items-center justify-center rounded text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] max-md:size-11 ${focusRing}`}
                    >
                      <GripVertical size={15} aria-hidden="true" />
                    </button>
                    {isSelected ? (
                      <>
                        {onOpen ? (
                          <Tool label={text.editorPanel} onClick={() => onOpen(block.id)}>
                            <SlidersHorizontal size={14} aria-hidden="true" />
                          </Tool>
                        ) : null}
                        <Tool label={text.editorDuplicate} onClick={() => onDuplicate(block.id)}>
                          <Copy size={14} aria-hidden="true" />
                        </Tool>
                        <Tool label={text.editorRemove} onClick={() => onRemove(block.id)}>
                          <Trash2 size={14} aria-hidden="true" />
                        </Tool>
                      </>
                    ) : null}
                  </div>
                  {stacked ? null : (
                    // The keyboard resizes with Shift and the arrow keys on the handle.
                    <div
                      aria-hidden="true"
                      data-resize={block.id}
                      {...pointer(block.id, 'size')}
                      className="absolute -right-1 -bottom-1 size-5 cursor-nwse-resize touch-none rounded-br-lg border-r-3 border-b-3 border-[var(--db-control-border)] group-hover/block:border-[var(--db-accent)]"
                    />
                  )}
                </>
              )}
            </div>
          )
        })}
      </div>
    </>
  )
}

const placeOf = ({ x, y, w, h }: PageBlock) => ({ x, y, w, h })

function Tool({
  label,
  onClick,
  children,
}: {
  label: string
  onClick: () => void
  children: React.ReactNode
}) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      onClick={onClick}
      className={`inline-flex size-7 items-center justify-center rounded text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] max-md:size-11 ${focusRing}`}
    >
      {children}
    </button>
  )
}
