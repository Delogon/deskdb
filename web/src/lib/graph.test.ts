import { describe, expect, it } from 'vitest'
import {
  chainFromTop,
  descendantCounts,
  emptyGraph,
  layersOf,
  mergeGraph,
  neighboursOf,
} from './graph'

const field = 'parent'
const edge = (from: string, to: string, fieldId = field) => ({ from, to, fieldId })
const node = (id: string, depth: number, tableId = 't') => ({ id, tableId, label: id, depth })

describe('descendantCounts', () => {
  const edges = [edge('b', 'a'), edge('c', 'a'), edge('d', 'b'), edge('e', 'd')]

  it('counts every level below each start', () => {
    const counts = descendantCounts(['a', 'b', 'c'], { edges, truncated: false }, field)
    expect(counts.get('a')).toEqual({ n: 4, atLeast: false })
    expect(counts.get('b')).toEqual({ n: 2, atLeast: false })
    expect(counts.get('c')).toEqual({ n: 0, atLeast: false })
  })

  it('gives lower bounds when the walk was cut, and nothing for a start with nothing below', () => {
    const counts = descendantCounts(['a', 'c'], { edges, truncated: true }, field)
    expect(counts.get('a')).toEqual({ n: 4, atLeast: true })
    expect(counts.has('c')).toBe(false)
  })

  it('ignores other link fields and survives a loop', () => {
    const counts = descendantCounts(
      ['a'],
      { edges: [edge('b', 'a'), edge('a', 'b'), edge('x', 'a', 'other')], truncated: false },
      field,
    )
    expect(counts.get('a')).toEqual({ n: 1, atLeast: false })
  })
})

describe('chainFromTop', () => {
  it('orders an ancestors walk from the top down to the record', () => {
    const nodes = [node('leaf', 0), node('mid', 1), node('top', 2)]
    expect(chainFromTop('leaf', { nodes })).toEqual(['top', 'mid', 'leaf'])
  })
})

describe('mergeGraph', () => {
  it('keeps the smallest distance and each edge once', () => {
    const first = mergeGraph(emptyGraph(), {
      nodes: [node('a', 0), node('b', 1)],
      edges: [edge('a', 'b')],
      truncated: false,
    })
    const next = mergeGraph(
      first,
      {
        nodes: [node('b', 0), node('c', 1)],
        edges: [edge('a', 'b'), edge('b', 'c')],
        truncated: true,
      },
      1,
    )
    expect([...next.nodes.values()].map((n) => [n.id, n.depth])).toEqual([
      ['a', 0],
      ['b', 1],
      ['c', 2],
    ])
    expect(next.edges).toHaveLength(2)
    expect(next.truncated).toBe(true)
  })

  it('holds at most the cap, drops the links to what it left out, and says so', () => {
    const many = Array.from({ length: 7 }, (_, i) => node(`n${i}`, i === 0 ? 0 : 1))
    const edges = many.slice(1).map((n) => edge('n0', n.id))
    const graph = mergeGraph(emptyGraph(), { nodes: many, edges, truncated: false }, 0, 5)
    expect(graph.nodes.size).toBe(5)
    expect(graph.capped).toBe(true)
    expect(graph.edges).toHaveLength(4)
    expect(graph.edges.every((e) => graph.nodes.has(e.from) && graph.nodes.has(e.to))).toBe(true)
  })
})

describe('the list alternative', () => {
  const graph = mergeGraph(emptyGraph(), {
    nodes: [node('b', 1), node('a', 0), node('c', 1), node('d', 2)],
    edges: [edge('a', 'b'), edge('a', 'c'), edge('c', 'd')],
    truncated: false,
  })

  it('groups nodes by distance from the start', () => {
    expect(layersOf(graph).map((l) => [l.depth, l.nodes.map((n) => n.id)])).toEqual([
      [0, ['a']],
      [1, ['b', 'c']],
      [2, ['d']],
    ])
  })

  it('names what each node is linked to, in either direction', () => {
    const near = neighboursOf(graph)
    expect(near.get('a')?.map((n) => n.id)).toEqual(['b', 'c'])
    expect(near.get('c')?.map((n) => n.id)).toEqual(['a', 'd'])
    expect(near.get('d')?.map((n) => n.id)).toEqual(['c'])
  })
})
