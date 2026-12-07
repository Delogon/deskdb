// The data of a tree view (M7-D11): the records of a table that hold their
// parent in a hierarchy field, loaded one branch at a time. Only the branches
// a person has opened are ever read, so a table of 100,000 records costs a
// page of roots and a page for each branch opened. Branches come from the
// records API (sorted by the view's sort, with the view's columns); how many
// records lie below each one comes from the traversal API.

import { useQuery } from '@tanstack/react-query'
import { useCallback, useEffect, useRef, useState } from 'react'
import { unwrap } from './api/errors'
import { type Filter, queryRecords, type Sort } from './api/generated'
import { keys } from './api/keys'
import { COUNT_LIMIT, type Count, chainFromTop, descendantCounts, traverse } from './graph'

/** The records read for one branch at a time. At most 100: the walk of the counts takes no more starts. */
export const BRANCH_PAGE = 100
/** The most pages of one branch read to find a record ("show in tree"). */
const FIND_PAGES = 50
export const ROOT = ''

export interface TreeRecord {
  id: string
  values: Record<string, unknown>
}

export interface Branch {
  ids: string[]
  cursor?: string
  /** Another page can be read. */
  more: boolean
  status: 'loading' | 'ready' | 'error'
  error?: string
}

export interface TreeState {
  records: Record<string, TreeRecord>
  /** The branches read so far, by parent id; ROOT holds the records without a parent. */
  branches: Record<string, Branch>
  open: Record<string, true>
  counts: Record<string, Count>
}

export interface TreeQuery {
  baseId: string
  tableId: string
  fieldId: string
  fieldIds: string[]
  filter?: Filter
  sorts?: Sort[]
}

const initial = (): TreeState => ({ records: {}, branches: {}, open: {}, counts: {} })

function branchFilter(query: TreeQuery, parent: string): Filter {
  const own: Filter =
    parent === ROOT
      ? { operator: 'isEmpty', fieldId: query.fieldId }
      : { operator: 'eq', fieldId: query.fieldId, value: parent }
  return query.filter ? { operator: 'and', args: [query.filter, own] } : own
}

async function readBranch(query: TreeQuery, parent: string, cursor?: string) {
  const page = await unwrap(
    queryRecords({
      path: { tableId: query.tableId },
      body: {
        limit: BRANCH_PAGE,
        cursor: cursor || undefined,
        filter: branchFilter(query, parent),
        sorts: query.sorts?.length ? query.sorts : undefined,
        fieldIds: query.fieldIds,
      },
    }),
  )
  return { records: page.records ?? [], next: page.nextCursor || undefined }
}

async function readCounts(query: TreeQuery, ids: string[]): Promise<Map<string, Count>> {
  if (!ids.length) return new Map()
  try {
    const result = await traverse(query.baseId, {
      mode: 'subtree',
      tableId: query.tableId,
      start: ids,
      linkFieldIds: [query.fieldId],
      limit: COUNT_LIMIT,
    })
    return descendantCounts(ids, result, query.fieldId)
  } catch {
    // The counts are a help; a refused or slow walk leaves them out.
    return new Map()
  }
}

export interface Tree {
  state: TreeState
  /** Opens or closes a record's branch, reading it the first time. */
  toggle: (id: string) => void
  /** Reads the next page of a branch. */
  more: (parent: string) => void
  /** Opens every branch above the record so that it shows. Resolves to whether it did. */
  reveal: (id: string) => Promise<boolean>
  /** Reads the root and every open branch again, after a change. */
  reload: () => Promise<void>
}

export function useTree(query: TreeQuery): Tree {
  const [state, setState] = useState<TreeState>(initial)
  const ref = useRef(state)
  const queryRef = useRef(query)
  queryRef.current = query
  const live = useRef(true)
  useEffect(() => {
    live.current = true
    return () => {
      live.current = false
    }
  }, [])

  const commit = useCallback((next: TreeState) => {
    ref.current = next
    if (live.current) setState(next)
  }, [])

  const absorb = useCallback(
    (parent: string, records: TreeRecord[], next: string | undefined, append: boolean) => {
      const was = ref.current
      const known = { ...was.records }
      for (const record of records)
        known[record.id] = { id: record.id, values: record.values ?? {} }
      const before = append ? (was.branches[parent]?.ids ?? []) : []
      const ids = [...before, ...records.map((record) => record.id)]
      commit({
        ...was,
        records: known,
        branches: {
          ...was.branches,
          [parent]: { ids, cursor: next, more: Boolean(next), status: 'ready' },
        },
      })
    },
    [commit],
  )

  const countBelow = useCallback(
    async (ids: string[]) => {
      const found = await readCounts(queryRef.current, ids)
      if (!found.size) return
      const counts = { ...ref.current.counts }
      for (const [id, count] of found) counts[id] = count
      commit({ ...ref.current, counts })
    },
    [commit],
  )

  const load = useCallback(
    async (parent: string, append: boolean) => {
      const was = ref.current.branches[parent]
      if (was?.status === 'loading') return
      commit({
        ...ref.current,
        branches: {
          ...ref.current.branches,
          [parent]: {
            ids: append ? (was?.ids ?? []) : [],
            more: false,
            status: 'loading',
            cursor: was?.cursor,
          },
        },
      })
      try {
        const { records, next } = await readBranch(
          queryRef.current,
          parent,
          append ? was?.cursor : undefined,
        )
        absorb(parent, records, next, append)
        void countBelow(records.map((record) => record.id))
      } catch (error) {
        commit({
          ...ref.current,
          branches: {
            ...ref.current.branches,
            [parent]: {
              ids: append ? (was?.ids ?? []) : [],
              cursor: was?.cursor,
              more: Boolean(was?.more),
              status: 'error',
              error: error instanceof Error ? error.message : String(error),
            },
          },
        })
      }
    },
    [absorb, commit, countBelow],
  )

  // The roots are read when the view opens.
  // biome-ignore lint/correctness/useExhaustiveDependencies: once per tree; a changed query remounts it
  useEffect(() => {
    void load(ROOT, false)
  }, [])

  const toggle = useCallback(
    (id: string) => {
      const open = { ...ref.current.open }
      if (open[id]) delete open[id]
      else {
        open[id] = true
        if (!ref.current.branches[id]) void load(id, false)
      }
      commit({ ...ref.current, open })
    },
    [commit, load],
  )

  const more = useCallback(
    (parent: string) => {
      if (ref.current.branches[parent]?.more) void load(parent, true)
    },
    [load],
  )

  const reveal = useCallback(
    async (id: string) => {
      const q = queryRef.current
      let chain: string[]
      try {
        const walk = await traverse(q.baseId, {
          mode: 'ancestors',
          tableId: q.tableId,
          start: [id],
          linkFieldIds: [q.fieldId],
        })
        chain = chainFromTop(id, walk)
      } catch {
        return false
      }
      let parent = ROOT
      for (const step of chain) {
        // Read pages of the branch until the step is among them.
        for (let pages = 0; pages < FIND_PAGES; pages++) {
          const branch = ref.current.branches[parent]
          if (branch?.ids.includes(step)) break
          if (branch?.status === 'loading') {
            await new Promise((resolve) => setTimeout(resolve, 30))
            continue
          }
          if (branch && !branch.more && branch.status === 'ready') return false
          await load(parent, Boolean(branch?.cursor))
        }
        if (!ref.current.branches[parent]?.ids.includes(step)) return false
        if (step !== id) {
          commit({ ...ref.current, open: { ...ref.current.open, [step]: true } })
          parent = step
        }
      }
      return true
    },
    [commit, load],
  )

  const readAgain = useCallback(async () => {
    const parents = [ROOT, ...Object.keys(ref.current.open)]
    const fresh = await Promise.all(
      parents.map(async (parent) => {
        try {
          return [parent, await readBranch(queryRef.current, parent)] as const
        } catch {
          return [parent, undefined] as const
        }
      }),
    )
    const branches: Record<string, Branch> = {}
    const records = { ...ref.current.records }
    const ids: string[] = []
    for (const [parent, answer] of fresh) {
      if (!answer) {
        const kept = ref.current.branches[parent]
        if (kept) branches[parent] = kept
        continue
      }
      for (const record of answer.records) {
        records[record.id] = { id: record.id, values: record.values ?? {} }
        ids.push(record.id)
      }
      branches[parent] = {
        ids: answer.records.map((record) => record.id),
        cursor: answer.next,
        more: Boolean(answer.next),
        status: 'ready',
      }
    }
    commit({ ...ref.current, records, branches, counts: {} })
    // A branch may have lost its last child; the counts are read again.
    for (let i = 0; i < ids.length; i += BRANCH_PAGE) void countBelow(ids.slice(i, i + BRANCH_PAGE))
  }, [commit, countBelow])

  // A reload that is under way answers a second request too.
  const reloading = useRef<Promise<void>>(undefined)
  const reload = useCallback(() => {
    reloading.current ??= (async () => {
      try {
        await readAgain()
      } finally {
        reloading.current = undefined
      }
    })()
    return reloading.current
  }, [readAgain])

  // The branches are kept here, not in the query cache, so the cache cannot tell
  // them when the table changed. This query holds nothing; it sits under the
  // table's data, so it is fetched again whenever a write or a live change
  // makes that data stale, and the tree reads its open branches again then.
  const tableChange = useQuery({
    queryKey: keys.graph(query.tableId, { tree: query.fieldId }),
    queryFn: () => Promise.resolve(Date.now()),
    staleTime: Number.POSITIVE_INFINITY,
  })
  const changedAt = useRef<number>(undefined)
  useEffect(() => {
    const at = tableChange.dataUpdatedAt
    if (!at) return
    if (changedAt.current !== undefined && changedAt.current !== at) void reload()
    changedAt.current = at
  }, [tableChange.dataUpdatedAt, reload])

  return { state, toggle, more, reveal, reload }
}
