// The drawing of the network view: a force layout of d3-force on a 2D
// canvas, with pan, zoom and hit testing of its own. It is its own chunk,
// loaded when a network view is first shown, and holds at most the 500 nodes
// the view allows. A canvas has no structure for assistive technology: the
// view offers the same graph as a list, and this component answers the
// keyboard itself (arrow keys, Enter, E, Space) and announces the node in focus.
import {
  forceCenter,
  forceCollide,
  forceLink,
  forceManyBody,
  forceSimulation,
  type SimulationLinkDatum,
  type SimulationNodeDatum,
} from 'd3-force'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { GraphEdge, GraphNode } from '../lib/graph'

export interface CanvasLabels {
  /** Names the drawing for a screen reader; the keys are explained in the hint. */
  name: string
  hint: string
  /** What a node announces: its label, table and links. */
  node: (label: string, table: string, links: number, selected: boolean) => string
}

interface Props {
  nodes: readonly GraphNode[]
  edges: readonly GraphEdge[]
  /** The colour of a node. */
  colorOf: (node: GraphNode) => string
  tableName: (tableId: string) => string
  /** Nodes on the path that was asked for. */
  highlighted: ReadonlySet<string>
  selected: ReadonlySet<string>
  /** The nodes the walk started from. */
  starts: ReadonlySet<string>
  labels: CanvasLabels
  onOpen: (node: GraphNode) => void
  onExpand: (node: GraphNode) => void
  onToggleSelect: (node: GraphNode) => void
}

interface Body extends SimulationNodeDatum {
  id: string
}

interface Link extends SimulationLinkDatum<Body> {
  key: string
}

const RADIUS = 9
const MIN_ZOOM = 0.1
const MAX_FIT = 2
const reduced = () =>
  typeof window !== 'undefined' &&
  typeof window.matchMedia === 'function' &&
  window.matchMedia('(prefers-reduced-motion: reduce)').matches

/** The zoom and pan that put every body, with room for its label, inside a canvas of this size. */
export function fitView(
  bodies: Iterable<{ x?: number; y?: number }>,
  width: number,
  height: number,
): { x: number; y: number; k: number } | undefined {
  let minX = Number.POSITIVE_INFINITY
  let maxX = Number.NEGATIVE_INFINITY
  let minY = Number.POSITIVE_INFINITY
  let maxY = Number.NEGATIVE_INFINITY
  for (const body of bodies) {
    if (body.x === undefined || body.y === undefined) continue
    minX = Math.min(minX, body.x)
    maxX = Math.max(maxX, body.x)
    minY = Math.min(minY, body.y)
    maxY = Math.max(maxY, body.y)
  }
  if (!Number.isFinite(minX)) return undefined
  const marginX = 90
  const marginY = 40
  const spanX = Math.max(maxX - minX, 1)
  const spanY = Math.max(maxY - minY, 1)
  const k = Math.min(
    MAX_FIT,
    Math.max(MIN_ZOOM, Math.min((width - 2 * marginX) / spanX, (height - 2 * marginY) / spanY)),
  )
  return { k, x: (-(minX + maxX) / 2) * k, y: (-(minY + maxY) / 2) * k }
}

function themeColor(element: Element, name: string, fallback: string): string {
  const value = getComputedStyle(element).getPropertyValue(name).trim()
  return value || fallback
}

export default function NetworkCanvas({
  nodes,
  edges,
  colorOf,
  tableName,
  highlighted,
  selected,
  starts,
  labels,
  onOpen,
  onExpand,
  onToggleSelect,
}: Props) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const bodies = useRef(new Map<string, Body>())
  const links = useRef<Link[]>([])
  const view = useRef({ x: 0, y: 0, k: 1 })
  // Once the person pans or zooms, the drawing stops fitting itself to the canvas.
  const adjusted = useRef(false)
  const frame = useRef(0)
  const [focus, setFocus] = useState<string>()
  const byId = useMemo(() => new Map(nodes.map((node) => [node.id, node])), [nodes])
  const order = useMemo(
    () => [...nodes].sort((a, b) => a.depth - b.depth || a.label.localeCompare(b.label)),
    [nodes],
  )
  const degree = useMemo(() => {
    const count = new Map<string, number>()
    for (const edge of edges) {
      count.set(edge.from, (count.get(edge.from) ?? 0) + 1)
      count.set(edge.to, (count.get(edge.to) ?? 0) + 1)
    }
    return count
  }, [edges])

  // Zoom and pan so that every node, with its label, fills the canvas.
  const fit = useCallback(() => {
    const el = canvas.current
    if (!el || adjusted.current) return
    const width = el.clientWidth
    const height = el.clientHeight
    if (!width || !height) return
    const next = fitView(bodies.current.values(), width, height)
    if (next) view.current = next
  }, [])

  const draw = useCallback(() => {
    const el = canvas.current
    const ctx = el?.getContext('2d')
    if (!el || !ctx) return
    const ratio = window.devicePixelRatio || 1
    const width = el.clientWidth
    const height = el.clientHeight
    if (el.width !== Math.round(width * ratio) || el.height !== Math.round(height * ratio)) {
      el.width = Math.round(width * ratio)
      el.height = Math.round(height * ratio)
    }
    const text = themeColor(el, '--db-text', '#13161e')
    const line = themeColor(el, '--db-border', '#9aa3b5')
    const accent = themeColor(el, '--db-accent', '#2457e6')
    const surface = themeColor(el, '--db-surface', '#ffffff')
    const { x, y, k } = view.current
    ctx.setTransform(ratio, 0, 0, ratio, 0, 0)
    ctx.clearRect(0, 0, width, height)
    ctx.translate(width / 2 + x, height / 2 + y)
    ctx.scale(k, k)
    for (const link of links.current) {
      const a = link.source as Body
      const b = link.target as Body
      const on = highlighted.has(a.id) && highlighted.has(b.id)
      ctx.beginPath()
      ctx.moveTo(a.x ?? 0, a.y ?? 0)
      ctx.lineTo(b.x ?? 0, b.y ?? 0)
      ctx.strokeStyle = on ? accent : line
      ctx.lineWidth = (on ? 3 : 1) / k
      ctx.stroke()
    }
    ctx.font = `${13 / k}px system-ui, sans-serif`
    ctx.textBaseline = 'top'
    ctx.textAlign = 'center'
    for (const node of nodes) {
      const body = bodies.current.get(node.id)
      if (!body) continue
      const px = body.x ?? 0
      const py = body.y ?? 0
      const r = (starts.has(node.id) ? RADIUS + 3 : RADIUS) / 1
      ctx.beginPath()
      ctx.arc(px, py, r, 0, Math.PI * 2)
      ctx.fillStyle = colorOf(node)
      ctx.fill()
      ctx.lineWidth = (selected.has(node.id) || highlighted.has(node.id) ? 3 : 1.5) / k
      ctx.strokeStyle = selected.has(node.id) || highlighted.has(node.id) ? accent : surface
      ctx.stroke()
      if (focus === node.id) {
        ctx.beginPath()
        ctx.arc(px, py, r + 5 / k, 0, Math.PI * 2)
        ctx.lineWidth = 2 / k
        ctx.strokeStyle = text
        ctx.stroke()
      }
      ctx.fillStyle = text
      ctx.fillText(
        node.label.length > 28 ? `${node.label.slice(0, 27)}…` : node.label,
        px,
        py + r + 3,
      )
    }
  }, [nodes, colorOf, highlighted, selected, starts, focus])

  // The layout: bodies keep their place when the graph grows, new ones start
  // next to a neighbour, and the simulation settles before it is drawn when
  // the person asks for less motion.
  useEffect(() => {
    const known = bodies.current
    const wanted = new Set(nodes.map((node) => node.id))
    for (const id of [...known.keys()]) if (!wanted.has(id)) known.delete(id)
    const near = new Map<string, string>()
    for (const edge of edges) {
      near.set(edge.from, edge.to)
      near.set(edge.to, edge.from)
    }
    for (const node of nodes) {
      if (known.has(node.id)) continue
      const anchor = known.get(near.get(node.id) ?? '')
      known.set(node.id, {
        id: node.id,
        x: (anchor?.x ?? 0) + (Math.random() - 0.5) * 30,
        y: (anchor?.y ?? 0) + (Math.random() - 0.5) * 30,
      })
    }
    links.current = edges
      .filter((edge) => known.has(edge.from) && known.has(edge.to))
      .map((edge) => ({ key: `${edge.from}>${edge.to}`, source: edge.from, target: edge.to }))
    const list = [...known.values()]
    const simulation = forceSimulation(list)
      .force(
        'link',
        forceLink<Body, Link>(links.current)
          .id((body) => body.id)
          .distance(60),
      )
      .force('charge', forceManyBody().strength(-120))
      .force('collide', forceCollide(RADIUS + 6))
      .force('center', forceCenter(0, 0))
      .alpha(1)
    if (reduced()) {
      simulation.stop()
      simulation.tick(300)
      fit()
      draw()
      return () => {}
    }
    simulation.tick(Math.min(120, 20 + nodes.length / 4))
    fit()
    simulation.on('tick', () => {
      cancelAnimationFrame(frame.current)
      frame.current = requestAnimationFrame(draw)
    })
    // Zoom to fit again once the layout has settled.
    simulation.on('end', () => {
      fit()
      draw()
    })
    return () => {
      simulation.stop()
      cancelAnimationFrame(frame.current)
    }
  }, [nodes, edges, draw, fit])

  useEffect(() => {
    draw()
  }, [draw])

  useEffect(() => {
    const el = canvas.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(() => {
      fit()
      draw()
    })
    observer.observe(el)
    return () => observer.disconnect()
  }, [draw, fit])

  const hit = (clientX: number, clientY: number): GraphNode | undefined => {
    const el = canvas.current
    if (!el) return undefined
    const box = el.getBoundingClientRect()
    const { x, y, k } = view.current
    const px = (clientX - box.left - box.width / 2 - x) / k
    const py = (clientY - box.top - box.height / 2 - y) / k
    let best: GraphNode | undefined
    let distance = (RADIUS + 5) ** 2
    for (const node of nodes) {
      const body = bodies.current.get(node.id)
      if (!body) continue
      const d = ((body.x ?? 0) - px) ** 2 + ((body.y ?? 0) - py) ** 2
      if (d <= distance) {
        distance = d
        best = node
      }
    }
    return best
  }

  const pending = useRef<number | undefined>(undefined)
  useEffect(() => () => window.clearTimeout(pending.current), [])
  const drag = useRef<{ x: number; y: number; moved: boolean } | undefined>(undefined)
  const onPointerDown = (event: React.PointerEvent<HTMLCanvasElement>) => {
    drag.current = { x: event.clientX, y: event.clientY, moved: false }
    event.currentTarget.setPointerCapture?.(event.pointerId)
  }
  const onPointerMove = (event: React.PointerEvent<HTMLCanvasElement>) => {
    const state = drag.current
    if (!state) return
    const dx = event.clientX - state.x
    const dy = event.clientY - state.y
    if (Math.abs(dx) + Math.abs(dy) > 3) state.moved = true
    if (!state.moved) return
    adjusted.current = true
    view.current.x += dx
    view.current.y += dy
    state.x = event.clientX
    state.y = event.clientY
    draw()
  }
  const onPointerUp = (event: React.PointerEvent<HTMLCanvasElement>) => {
    const state = drag.current
    drag.current = undefined
    if (!state || state.moved) return
    const node = hit(event.clientX, event.clientY)
    if (!node) return
    setFocus(node.id)
    if (event.shiftKey) {
      onToggleSelect(node)
      return
    }
    // A double click expands: wait a moment to see whether one follows.
    window.clearTimeout(pending.current)
    pending.current = window.setTimeout(() => onOpen(node), 250)
  }
  const onWheel = (event: React.WheelEvent<HTMLCanvasElement>) => {
    const factor = event.deltaY < 0 ? 1.15 : 1 / 1.15
    adjusted.current = true
    view.current.k = Math.min(4, Math.max(MIN_ZOOM, view.current.k * factor))
    draw()
  }

  const move = (delta: number) => {
    if (!order.length) return
    const at = order.findIndex((node) => node.id === focus)
    const next = order[(at + delta + order.length) % order.length]
    if (next) setFocus(next.id)
  }
  const onKeyDown = (event: React.KeyboardEvent<HTMLCanvasElement>) => {
    const node = focus ? byId.get(focus) : undefined
    switch (event.key) {
      case 'ArrowRight':
      case 'ArrowDown':
        move(1)
        break
      case 'ArrowLeft':
      case 'ArrowUp':
        move(-1)
        break
      case 'Home':
        if (order[0]) setFocus(order[0].id)
        break
      case 'End':
        if (order.length) setFocus(order[order.length - 1]?.id)
        break
      case 'Enter':
        if (node) onOpen(node)
        break
      case 'e':
      case 'E':
        if (node) onExpand(node)
        break
      case ' ':
        if (node) onToggleSelect(node)
        break
      case '+':
      case '=':
        adjusted.current = true
        view.current.k = Math.min(4, view.current.k * 1.2)
        draw()
        break
      case '-':
        adjusted.current = true
        view.current.k = Math.max(MIN_ZOOM, view.current.k / 1.2)
        draw()
        break
      default:
        return
    }
    event.preventDefault()
  }
  const focused = focus ? byId.get(focus) : undefined

  return (
    <div className="relative min-h-0 flex-1">
      <canvas
        ref={canvas}
        aria-label={labels.name}
        aria-description={labels.hint}
        tabIndex={0}
        className="h-full w-full touch-none bg-[var(--db-surface)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={onPointerUp}
        onWheel={onWheel}
        onDoubleClick={(event) => {
          window.clearTimeout(pending.current)
          const node = hit(event.clientX, event.clientY)
          if (node) onExpand(node)
        }}
        onKeyDown={onKeyDown}
        onFocus={() => setFocus((current) => current ?? order[0]?.id)}
      />
      <p className="sr-only" aria-live="polite">
        {focused
          ? labels.node(
              focused.label,
              tableName(focused.tableId),
              degree.get(focused.id) ?? 0,
              selected.has(focused.id),
            )
          : ''}
      </p>
    </div>
  )
}
