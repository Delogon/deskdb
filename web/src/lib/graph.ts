// Reading the links of a base for the tree and network views (M7-D11): the
// traversal endpoint, and the pure arithmetic over its answers. Everything the
// views show comes through these two reads and the records API, so what the
// caller may not see is never here to be shown.

import { unwrap } from './api/errors'
import {
  type Edge,
  type Request as TraverseRequest,
  type Result as TraverseResult,
  traverseBase,
} from './api/generated'

export type { TraverseRequest, TraverseResult }

/** The most records the pictures of the network view draw. */
export const NETWORK_NODE_CAP = 500
/** The most records one count of a tree asks the server for. */
export const COUNT_LIMIT = 1000

/** Asks the traversal endpoint of a base. */
export async function traverse(baseId: string, body: TraverseRequest): Promise<TraverseResult> {
  return unwrap(traverseBase({ path: { baseId }, body }))
}

/** A count of records that may be a lower bound, because the walk was cut. */
export interface Count {
  n: number
  /** The walk stopped before it was done: there may be more. */
  atLeast: boolean
}

/**
 * How many records lie below each start record, from the answer to a subtree
 * walk over a hierarchy field. An edge reads from the child that holds the
 * link to its parent. A cut walk (truncated) gives lower bounds, and a
 * start that shows nothing below it then stays unknown (absent).
 */
export function descendantCounts(
  starts: readonly string[],
  result: Pick<TraverseResult, 'edges' | 'truncated'>,
  fieldId: string,
): Map<string, Count> {
  const children = new Map<string, string[]>()
  for (const edge of result.edges ?? []) {
    if (edge.fieldId !== fieldId) continue
    const list = children.get(edge.to)
    if (list) list.push(edge.from)
    else children.set(edge.to, [edge.from])
  }
  const counts = new Map<string, Count>()
  for (const start of starts) {
    const seen = new Set<string>([start])
    const stack = [start]
    while (stack.length) {
      const id = stack.pop() as string
      for (const child of children.get(id) ?? []) {
        if (!seen.has(child)) {
          seen.add(child)
          stack.push(child)
        }
      }
    }
    const n = seen.size - 1
    if (n === 0 && result.truncated) continue
    counts.set(start, { n, atLeast: result.truncated })
  }
  return counts
}

/** The chain from the top down to the record, from an ancestors walk (the record last). */
export function chainFromTop(record: string, result: Pick<TraverseResult, 'nodes'>): string[] {
  const nodes = [...(result.nodes ?? [])].sort((a, b) => b.depth - a.depth)
  const chain = nodes.map((node) => node.id)
  return chain.includes(record) ? chain : [...chain, record]
}

/** What the network view holds of the graph it draws. */
export interface GraphNode {
  id: string
  tableId: string
  label: string
  /** Links from the nearest start record. */
  depth: number
}

export interface GraphEdge extends Edge {}

export interface Graph {
  nodes: Map<string, GraphNode>
  edges: GraphEdge[]
  /** Something was left out: a cap cut the walk, or a hidden field or table ended it. */
  truncated: boolean
  /** More records were reached than the picture holds. */
  capped: boolean
}

export const emptyGraph = (): Graph => ({
  nodes: new Map(),
  edges: [],
  truncated: false,
  capped: false,
})

/**
 * Adds an answer to the graph. A record keeps the smallest depth it was met
 * at, plus the depth of the record the walk started from (offset). Records
 * beyond the cap are left out, with the links to them.
 */
export function mergeGraph(
  graph: Graph,
  result: Pick<TraverseResult, 'nodes' | 'edges' | 'truncated'>,
  offset = 0,
  cap = NETWORK_NODE_CAP,
): Graph {
  const nodes = new Map(graph.nodes)
  let capped = graph.capped
  for (const node of result.nodes ?? []) {
    const depth = node.depth + offset
    const known = nodes.get(node.id)
    if (known) {
      if (depth < known.depth) nodes.set(node.id, { ...known, depth })
    } else if (nodes.size >= cap) {
      capped = true
    } else {
      nodes.set(node.id, { id: node.id, tableId: node.tableId, label: node.label, depth })
    }
  }
  const seen = new Set(graph.edges.map(edgeKey))
  const edges = [...graph.edges]
  for (const edge of result.edges ?? []) {
    if (!nodes.has(edge.from) || !nodes.has(edge.to)) continue
    const key = edgeKey(edge)
    if (!seen.has(key)) {
      seen.add(key)
      edges.push(edge)
    }
  }
  return { nodes, edges, truncated: graph.truncated || result.truncated, capped }
}

export function edgeKey(edge: Edge): string {
  return `${edge.fieldId}:${edge.from}:${edge.to}`
}

/** The nodes by distance from the start, with what each is linked to: the picture as a list. */
export function layersOf(graph: Graph): { depth: number; nodes: GraphNode[] }[] {
  const byDepth = new Map<number, GraphNode[]>()
  for (const node of graph.nodes.values()) {
    const list = byDepth.get(node.depth)
    if (list) list.push(node)
    else byDepth.set(node.depth, [node])
  }
  return [...byDepth.keys()]
    .sort((a, b) => a - b)
    .map((depth) => ({
      depth,
      nodes: (byDepth.get(depth) ?? []).sort((a, b) => a.label.localeCompare(b.label)),
    }))
}

/** The nodes linked to each node, in either direction. */
export function neighboursOf(graph: Graph): Map<string, GraphNode[]> {
  const out = new Map<string, GraphNode[]>()
  const add = (from: string, to: string) => {
    const target = graph.nodes.get(to)
    if (!target) return
    const list = out.get(from)
    if (list) {
      if (!list.includes(target)) list.push(target)
    } else out.set(from, [target])
  }
  for (const edge of graph.edges) {
    add(edge.from, edge.to)
    add(edge.to, edge.from)
  }
  for (const list of out.values()) list.sort((a, b) => a.label.localeCompare(b.label))
  return out
}
