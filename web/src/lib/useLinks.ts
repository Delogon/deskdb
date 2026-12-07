// The record state behind link cells: what linked records are called, and
// who claims a record in a one-to-many link. Both live in the query cache
// under keys.links, so a record change refetches them with the records.

import {
  type GridUser,
  type LinkRecord,
  type LinkRecordPage,
  parseClipboardCell,
} from '@deskdb/grid'
import { type InfiniteData, useQueries, useQueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { RecordsPage } from './api/generated'
import type { Field } from './api/queries'
import {
  createLinkRecords,
  keys,
  LINK_LABEL_PAGE_LIMIT,
  linkClaimsOptions,
  linkKnownOptions,
  linkLabelPageOptions,
  rememberLinkLabel,
  searchLinkRecords,
  tableOptions,
} from './api/queries'
import { fieldOptions, toGridColumn } from './fieldTypes'
import {
  linkClaims as collectLinkClaims,
  getLinkIds,
  linkOptionsOf,
  mergeClaims,
  primaryField,
  recordLabel,
} from './links'

type Labels = Readonly<Record<string, Readonly<Record<string, string>>>>
type Claims = Readonly<Record<string, ReadonlyMap<string, readonly string[]> | undefined>>

/**
 * The table a reference field of a time series points at (M7-D07). Its cells
 * are named like a link's, from the same label pages.
 */
function referenceTarget(field: Field): string | undefined {
  if (field.type !== 'reference') return undefined
  const id = fieldOptions(field)?.tableId
  return typeof id === 'string' && id ? id : undefined
}

/** The link and reference fields of a table, by the id of the table they point at. */
function linkFieldsByTarget(fields: readonly Field[]): Map<string, string[]> {
  const byTarget = new Map<string, string[]>()
  for (const field of fields) {
    const target = linkOptionsOf(field)?.targetTableId ?? referenceTarget(field)
    if (!target) continue
    byTarget.set(target, [...(byTarget.get(target) ?? []), field.id])
  }
  return byTarget
}

/** Each table the link fields point at, with the field its records are shown by. */
function useLinkTargets(fields: readonly Field[], enabled: boolean) {
  const targets = useMemo(() => [...linkFieldsByTarget(fields).keys()], [fields])
  const tables = useQueries({
    queries: targets.map((tableId) => ({ ...tableOptions(tableId), enabled })),
  })
  const primaries = tables.map((table) => primaryField(table.data))
  return (
    // biome-ignore lint/correctness/useExhaustiveDependencies: the primary fields are spread into the list
    useMemo(
      () => targets.map((tableId, index) => ({ tableId, primary: primaries[index] })),
      [targets, ...primaries],
    )
  )
}

/**
 * Labels of the linked records of every link field, by field id. A label is
 * the primary value of the linked record, or `untitled` when that is blank.
 * The labels come from the linked table's records, read page by page until
 * the records the given records link to are all named, and from what the
 * picker has seen. A record beyond the last page read stays unnamed, and a
 * cell shows it by its id.
 */
export function useLinkLabels({
  tableId,
  fields,
  records,
  untitled,
  users,
}: {
  tableId: string | undefined
  fields: readonly Field[]
  records: readonly ({ values?: Record<string, unknown> } | undefined)[]
  /** What a record whose primary value is blank is called. */
  untitled: string
  users?: readonly GridUser[]
}): Labels {
  const queryClient = useQueryClient()
  const byTarget = useMemo(() => linkFieldsByTarget(fields), [fields])
  const targets = useLinkTargets(fields, Boolean(tableId))
  const known = useQueries({
    queries: targets.map(({ tableId: id }) => linkKnownOptions(id)),
  })
  const [pages, setPages] = useState<Readonly<Record<string, number>>>({})

  // The record ids the given records link to, by target table.
  const needed = useMemo(() => {
    const ids = new Map<string, Set<string>>()
    for (const [targetTableId, fieldIds] of byTarget) {
      const wanted = new Set<string>()
      for (const record of records) {
        for (const fieldId of fieldIds) {
          const value = record?.values?.[fieldId]
          if (typeof value === 'string' && value) wanted.add(value) // a reference (M7-D07)
          for (const id of getLinkIds(value)) wanted.add(id)
        }
      }
      ids.set(targetTableId, wanted)
    }
    return ids
  }, [byTarget, records])

  const labelPages = useQueries({
    queries: targets.flatMap(({ tableId: id, primary }) =>
      primary
        ? Array.from({ length: pages[id] ?? 0 }, (_, page) =>
            linkLabelPageOptions(queryClient, id, primary.id, page),
          )
        : [],
    ),
  })
  const knownRef = useRef(known)
  knownRef.current = known
  const labelPagesRef = useRef(labelPages)
  labelPagesRef.current = labelPages
  // The labels of a page are read once per page, not once per render.
  const pageLabels = useRef(
    new WeakMap<RecordsPage, { untitled: string; labels: Record<string, string> }>(),
  )

  const pagesVersion = labelPages.map((page) => page.dataUpdatedAt).join(',')
  const knownVersion = known.map((entry) => entry.dataUpdatedAt).join(',')

  // Per target: the labels read so far, how many wanted ids are still
  // unnamed, how many pages were read, and whether another page follows.
  const progress =
    // biome-ignore lint/correctness/useExhaustiveDependencies: the versions stand in for the query results
    useMemo(() => {
      const items: {
        tableId: string
        count: number
        loaded: number
        hasMore: boolean
        unresolved: number
        labels: Record<string, string>
      }[] = []
      let cursor = 0
      targets.forEach(({ tableId: id, primary }, index) => {
        const count = pages[id] ?? 0
        const labels: Record<string, string> = {}
        let hasMore = false
        let loaded = 0
        for (const page of labelPagesRef.current.slice(cursor, cursor + count)) {
          const data = page.data
          if (!data) continue
          loaded += 1
          hasMore = Boolean(data.nextCursor)
          let read = pageLabels.current.get(data)
          if (!read || read.untitled !== untitled) {
            const pageText: Record<string, string> = {}
            for (const record of data.records ?? []) {
              pageText[record.id] = recordLabel(record, primary, untitled, users)
            }
            read = { untitled, labels: pageText }
            pageLabels.current.set(data, read)
          }
          Object.assign(labels, read.labels)
        }
        cursor += count
        const seen = knownRef.current[index]?.data
        const unresolved = [...(needed.get(id) ?? [])].filter(
          (recordId) => labels[recordId] === undefined && seen?.[recordId] === undefined,
        ).length
        items.push({ tableId: id, count, loaded, hasMore, unresolved, labels })
      })
      return items
    }, [targets, pages, needed, untitled, users, pagesVersion, knownVersion])
  const progressRef = useRef(progress)
  progressRef.current = progress

  // Reads another page while a linked record is unnamed and one follows.
  const progressKey = JSON.stringify(
    progress.map(({ tableId: id, count, hasMore, unresolved }) => [id, count, hasMore, unresolved]),
  )
  // biome-ignore lint/correctness/useExhaustiveDependencies: the key stands in for the progress
  useEffect(() => {
    const next: Record<string, number> = {}
    for (const { tableId: id, count, hasMore, unresolved } of progressRef.current) {
      if (unresolved > 0 && count < LINK_LABEL_PAGE_LIMIT && (count === 0 || hasMore)) {
        next[id] = count + 1
      }
    }
    if (Object.keys(next).length > 0) setPages((previous) => ({ ...previous, ...next }))
  }, [progressKey])

  return (
    // biome-ignore lint/correctness/useExhaustiveDependencies: the versions stand in for the query results
    useMemo(() => {
      const byField: Record<string, Record<string, string>> = {}
      progressRef.current.forEach(({ tableId: id, loaded, labels }, index) => {
        // What the picker has just seen is newer than a page read earlier.
        const seen = knownRef.current[index]?.data ?? {}
        // Until a page or a search has named anything, the field has no
        // labels at all, and its cells wait instead of showing record ids.
        if (loaded === 0 && Object.keys(seen).length === 0) return
        const merged = { ...labels, ...seen }
        for (const fieldId of byTarget.get(id) ?? []) byField[fieldId] = merged
      })
      return byField
    }, [byTarget, pagesVersion, knownVersion])
  )
}

/**
 * Who links to which record through each one-to-many link field, by field
 * id: a map from the linked record to the records that hold it. A many-to-many
 * field keeps no claims.
 */
export function useLinkClaims(tableId: string | undefined, fields: readonly Field[]): Claims {
  const oneToMany = useMemo(
    () =>
      fields.flatMap((field) => (linkOptionsOf(field)?.relation === 'oneToMany' ? [field.id] : [])),
    [fields],
  )
  const results = useQueries({
    queries: oneToMany.map((fieldId) => linkClaimsOptions(tableId ?? '', fieldId, 'oneToMany')),
  })
  const resultsRef = useRef(results)
  resultsRef.current = results
  const version = results.map((result) => result.dataUpdatedAt).join(',')
  return (
    // biome-ignore lint/correctness/useExhaustiveDependencies: the version stands in for the query results
    useMemo(
      () =>
        Object.fromEntries(
          oneToMany.map((fieldId, index) => [fieldId, resultsRef.current[index]?.data]),
        ),
      [oneToMany, version],
    )
  )
}

/**
 * What the link pickers need: searching the records a link field can link to,
 * and creating one from the picker. `canCreate` is whether the person may add
 * records to the linked table; `onError` says what went wrong when creating.
 */
export function useLinkPicker({
  tableId,
  fields,
  users,
  untitled,
  canCreate,
  onError,
}: {
  tableId: string | undefined
  fields: readonly Field[]
  users: readonly GridUser[] | undefined
  untitled: string
  canCreate: boolean
  onError: (error: unknown) => void
}) {
  const queryClient = useQueryClient()
  const linkClaims = useLinkClaims(tableId, fields)

  /** The table a link field points at, with the field its records are shown by. */
  const linkTarget = useCallback(
    async (columnId: string) => {
      const link = linkOptionsOf(fields.find((item) => item.id === columnId))
      if (!link) return undefined
      const table = await queryClient.fetchQuery({
        ...tableOptions(link.targetTableId),
        staleTime: 30_000,
      })
      return { link, table, primary: primaryField(table) }
    },
    [queryClient, fields],
  )

  /** Who holds which record through a one-to-many field, as far as the page knows. */
  const claimsFor = useCallback(
    async (columnId: string) => {
      const owner = tableId ?? ''
      const known = linkClaims[columnId]
      // The records the grid has loaded are the newest word on their own links.
      const loaded = queryClient
        .getQueriesData<InfiniteData<RecordsPage, string>>({ queryKey: keys.records(owner) })
        .flatMap(([, pages]) => pages?.pages.flatMap((page) => page.records ?? []) ?? [])
      const loadedIds = new Set(loaded.map(({ id }) => id))
      const merged = new Map<string, string[]>()
      for (const [target, sources] of known ?? []) {
        const kept = sources.filter((sourceId) => !loadedIds.has(sourceId))
        if (kept.length > 0) merged.set(target, kept)
      }
      mergeClaims(merged, collectLinkClaims(loaded, columnId))
      if (!known) {
        mergeClaims(
          merged,
          await queryClient.fetchQuery(linkClaimsOptions(owner, columnId, 'oneToMany')),
        )
      }
      return merged
    },
    [queryClient, linkClaims, tableId],
  )

  const search = useCallback(
    async (columnId: string, query: string): Promise<LinkRecordPage> => {
      const target = await linkTarget(columnId)
      if (!target?.primary) return { records: [] }
      const page = await searchLinkRecords(queryClient, {
        tableId: target.link.targetTableId,
        fieldId: target.primary.id,
        query,
      })
      const claims = target.link.relation === 'oneToMany' ? await claimsFor(columnId) : undefined
      return {
        more: Boolean(page.nextCursor),
        records: (page.records ?? []).map((record) => {
          const label = recordLabel(record, target.primary, untitled, users)
          rememberLinkLabel(queryClient, target.link.targetTableId, record.id, label)
          return { id: record.id, label, claimedBy: claims?.get(record.id) }
        }),
      }
    },
    [queryClient, untitled, users, linkTarget, claimsFor],
  )

  const create = useCallback(
    async (columnId: string, text: string): Promise<LinkRecord | null> => {
      const target = await linkTarget(columnId)
      if (!target?.primary) return null
      let value: unknown
      try {
        value = parseClipboardCell(text, toGridColumn(target.primary), users)
      } catch {
        return null
      }
      if (value === null) return null
      try {
        const [record] = await createLinkRecords(queryClient, target.link.targetTableId, {
          [target.primary.id]: value,
        })
        if (!record) return null
        const label = recordLabel(record, target.primary, untitled, users)
        rememberLinkLabel(queryClient, target.link.targetTableId, record.id, label)
        return { id: record.id, label }
      } catch (err) {
        onError(err)
        return null
      }
    },
    [queryClient, untitled, users, onError, linkTarget],
  )

  return { search, create: canCreate ? create : undefined }
}
