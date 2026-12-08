// A small in-memory server for the tests of the tree and network views: the
// four calls they make (table, records, walks, record update), over a graph
// that the test describes. Counts every request so a test can say how many
// the view needed.
import { vi } from 'vitest'
import type { Field, Filter } from '../lib/api/generated'
import * as generated from '../lib/api/generated'

export const TABLE = 'table-1'
export const NAME: Field = field('name', 'Name', 'text', { isPrimary: true })
export const PARENT: Field = field('parent', 'Parent', 'link', {
  link: {
    targetTableId: TABLE,
    relation: 'oneToMany',
    deleteBehavior: 'clearReference',
    selfLink: true,
    hierarchy: true,
  },
})
export const NOTE: Field = field('note', 'Note', 'text')
export const CREATED: Field = field('created', 'Created', 'createdTime', { readOnly: true })

function field(id: string, name: string, type: string, extra: Partial<Field> = {}): Field {
  return {
    id,
    name,
    type,
    description: '',
    isPrimary: false,
    options: {},
    ordinal: 0,
    readOnly: false,
    required: false,
    sortable: true,
    tableId: TABLE,
    unique: false,
    virtual: false,
    ...extra,
  }
}

export interface Row {
  id: string
  name: string
  parent?: string
  note?: string
  created?: string
}

export interface Fake {
  calls: { records: number; traverse: number; update: number }
  /** The records of the last moves, as [id, parent]. */
  moves: [string, string | null][]
  rows: Map<string, Row>
}

const ok = <T>(data: T) => ({
  data,
  response: { ok: true, status: 200 } as Response,
  request: new Request('http://x'),
})
const refused = (detail: string) => ({
  error: { status: 422, detail },
  response: { ok: false, status: 422 } as Response,
  request: new Request('http://x'),
})

function children(rows: Iterable<Row>) {
  const out = new Map<string, string[]>()
  for (const row of rows) {
    if (!row.parent) continue
    out.set(row.parent, [...(out.get(row.parent) ?? []), row.id])
  }
  return out
}

/** Installs the fake over the mocked generated client. The test mocks '../lib/api/generated'. */
export function installFake(rows: Row[], options: { refuseLoops?: boolean } = {}): Fake {
  const fake: Fake = {
    calls: { records: 0, traverse: 0, update: 0 },
    moves: [],
    rows: new Map(rows.map((r) => [r.id, { ...r }])),
  }
  const sdk = vi.mocked(generated)
  sdk.getTable.mockImplementation((async () =>
    ok({
      id: TABLE,
      baseId: 'base-1',
      name: 'Departments',
      ordinal: 0,
      createdAt: '',
      fields: [NAME, PARENT, NOTE, CREATED],
      views: [],
    })) as never)
  sdk.listTables.mockImplementation((async () =>
    ok([{ id: TABLE, baseId: 'base-1', name: 'Departments', ordinal: 0, createdAt: '' }])) as never)
  sdk.queryRecords.mockImplementation((async ({
    body,
  }: {
    body: { filter?: Filter; limit?: number; cursor?: string; search?: string }
  }) => {
    fake.calls.records++
    let list = [...fake.rows.values()]
    const walk = (f: Filter | undefined) => {
      if (!f) return
      if (f.operator === 'and') (f.args ?? []).forEach(walk)
      else if (f.operator === 'isEmpty') list = list.filter((r) => !r.parent)
      else if (f.operator === 'eq') list = list.filter((r) => r.parent === f.value)
    }
    walk(body.filter)
    if (body.search)
      list = list.filter((r) => r.name.toLowerCase().includes((body.search ?? '').toLowerCase()))
    const from = Number(body.cursor ?? 0)
    const size = body.limit ?? 50
    const page = list.slice(from, from + size)
    return ok({
      records: page.map((r) => ({
        id: r.id,
        values: {
          name: r.name,
          note: r.note ?? null,
          created: r.created ?? null,
          parent: r.parent ? [r.parent] : null,
        },
      })),
      nextCursor: from + size < list.length ? String(from + size) : undefined,
    })
  }) as never)
  sdk.traverseBase.mockImplementation((async ({ body }: { body: Record<string, unknown> }) => {
    fake.calls.traverse++
    const start = body.start as string[]
    const limit = (body.limit as number) ?? 200
    const kids = children(fake.rows.values())
    const nodes: { id: string; tableId: string; label: string; depth: number }[] = []
    const edges: { from: string; to: string; fieldId: string }[] = []
    const seen = new Set<string>()
    let truncated = false
    const add = (id: string, depth: number) => {
      if (seen.has(id)) return false
      if (nodes.length >= limit) {
        truncated = true
        return false
      }
      seen.add(id)
      nodes.push({ id, tableId: TABLE, label: fake.rows.get(id)?.name ?? id, depth })
      return true
    }
    for (const id of start) add(id, 0)
    if (body.mode === 'neighbours' || body.mode === 'path') {
      // Both directions, one level at a time; a path stops at the record it looks for.
      const around = (id: string) => [
        ...(fake.rows.get(id)?.parent ? [fake.rows.get(id)?.parent as string] : []),
        ...(kids.get(id) ?? []),
      ]
      const via = new Map<string, string>()
      let frontier = [...start]
      for (
        let depth = 1;
        frontier.length && depth <= ((body.maxDepth as number) ?? (body.mode === 'path' ? 6 : 2));
        depth++
      ) {
        const next: string[] = []
        for (const id of frontier) {
          for (const other of around(id)) {
            if (add(other, depth)) {
              next.push(other)
              via.set(other, id)
            }
            if (seen.has(other)) {
              const child = fake.rows.get(id)?.parent === other
              edges.push(
                child
                  ? { from: id, to: other, fieldId: PARENT.id }
                  : { from: other, to: id, fieldId: PARENT.id },
              )
            }
          }
        }
        frontier = next
      }
      if (body.mode === 'path') {
        const to = body.to as string
        if (!via.has(to) && !start.includes(to))
          return ok({ nodes: [], edges: [], truncated, found: false })
        const path = [to]
        while (via.has(path[0] as string)) path.unshift(via.get(path[0] as string) as string)
        const keep = new Set(path)
        const picked = nodes
          .filter((n) => keep.has(n.id))
          .map((n) => ({ ...n, depth: path.indexOf(n.id) }))
        const joined = edges.filter(
          (e, i) =>
            keep.has(e.from) &&
            keep.has(e.to) &&
            edges.findIndex((o) => o.from === e.from && o.to === e.to) === i,
        )
        return ok({ nodes: picked, edges: joined, truncated: false, found: true, path })
      }
    } else if (body.mode === 'ancestors') {
      for (let at = start[0]; at; ) {
        const parent = fake.rows.get(at)?.parent
        if (!parent) break
        add(parent, nodes.length)
        edges.push({ from: at, to: parent, fieldId: PARENT.id })
        at = parent
      }
    } else {
      let frontier = [...start]
      for (let depth = 1; frontier.length && depth <= ((body.maxDepth as number) ?? 12); depth++) {
        const next: string[] = []
        for (const id of frontier) {
          for (const child of kids.get(id) ?? []) {
            if (add(child, depth)) next.push(child)
            if (seen.has(child)) edges.push({ from: child, to: id, fieldId: PARENT.id })
          }
        }
        frontier = next
      }
    }
    return ok({ nodes, edges, truncated })
  }) as never)
  sdk.updateRecords.mockImplementation((async ({
    body,
  }: {
    body: { records: { id: string; values: Record<string, unknown> }[] }
  }) => {
    fake.calls.update++
    for (const { id, values } of body.records) {
      const parent = (values.parent as string[] | null)?.[0] ?? null
      for (let up = parent; options.refuseLoops && up; up = fake.rows.get(up)?.parent ?? null) {
        if (up === id) return refused('This would make a loop: A > B > A')
      }
      fake.moves.push([id, parent])
      const row = fake.rows.get(id)
      if (row) row.parent = parent ?? undefined
    }
    return ok({ records: body.records.map((r) => ({ id: r.id, values: r.values })) })
  }) as never)
  return fake
}
