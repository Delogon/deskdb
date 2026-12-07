// What a finding of table health says in words. The server sends a kind and
// evidence (numbers, timestamps, names); the words are here, in both
// languages. A finding another part of DeskDB adds, whose words are not here
// yet, still shows its kind and its evidence.

import type { FindingView } from '../lib/api/tableHealth'
import { fill, type Messages } from '../lib/i18n'

type T = Messages

export interface FindingText {
  title: string
  body: string
  /** Further sentences, shown as a list. */
  points: string[]
  /** A page that explains more, opened in a new tab. */
  link?: { href: string; label: string }
}

/** The guide page of large-table mode. */
export const LARGE_TABLES_GUIDE =
  'https://github.com/Delogon/deskdb/blob/main/docs/guide/large-tables.md'

/** The guide page of converting a table (M7-D15). */
export const CONVERT_GUIDE =
  'https://github.com/Delogon/deskdb/blob/main/docs/guide/converting-a-table.md'

/** The guide page of automatic indexes. */
export const INDEXES_GUIDE =
  'https://github.com/Delogon/deskdb/blob/main/docs/guide/automatic-indexes.md'

const num = (v: unknown) => (typeof v === 'number' ? v : Number(v ?? 0))

/** A number the way a person reads it: 1,200,000. */
export function count(n: number, locale: string): string {
  return new Intl.NumberFormat(locale).format(Math.round(n))
}

/** A size in bytes the way a person reads it. */
export function sizeOf(n: number, locale: string): string {
  if (n < 1024) return `${n} B`
  const units = ['KB', 'MB', 'GB', 'TB', 'PB']
  let value = n / 1024
  let i = 0
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024
    i++
  }
  return `${new Intl.NumberFormat(locale, { maximumFractionDigits: 1 }).format(value)} ${units[i]}`
}

function day(iso: unknown, locale: string): string {
  const d = new Date(String(iso))
  return Number.isNaN(d.getTime()) ? '' : d.toLocaleDateString(locale)
}

function evidenceLines(ev: Record<string, unknown>): string[] {
  return Object.entries(ev).map(
    ([k, v]) => `${k}: ${typeof v === 'object' ? JSON.stringify(v) : String(v)}`,
  )
}

/** The words of one finding. */
export function describeFinding(f: FindingView, t: T, locale: string): FindingText {
  const ev = (f.evidence ?? {}) as Record<string, unknown>
  switch (f.kind) {
    case 'table.bloat': {
      const dead = num(ev.deadRows)
      const live = num(ev.liveRows)
      const body = fill(t.healthBloatBody, {
        percent: `${Math.round(num(ev.deadRatio) * 100)} %`,
        dead: count(dead, locale),
        total: count(dead + live, locale),
      })
      const cleaned = ev.lastAutovacuum
        ? fill(t.healthBloatCleaned, { when: day(ev.lastAutovacuum, locale) })
        : t.healthBloatNever
      return {
        title: t.healthBloatTitle,
        body: `${body} ${cleaned}`,
        points: [],
      }
    }
    case 'table.stale_statistics': {
      const rows = count(num(ev.rows), locale)
      const body =
        ev.reason === 'never'
          ? fill(t.healthStaleNever, { rows })
          : fill(t.healthStaleChanged, {
              changed: count(num(ev.changedSinceAnalyze), locale),
              rows,
              when: day(ev.lastAnalyze, locale),
            })
      return { title: t.healthStaleTitle, body, points: [] }
    }
    case 'table.large':
      return {
        title: t.healthLargeTitle,
        body: fill(t.healthLargeBody, {
          largeRows: count(num(ev.largeRows), locale),
          rows: count(num(ev.rows), locale),
        }),
        points: [
          t.healthLargeCapped,
          t.healthLargeIndexes,
          t.healthLargeFullText,
          t.healthLargeGroups,
          t.healthLargeBulk,
          t.healthLargeSlow,
        ],
        link: { href: LARGE_TABLES_GUIDE, label: t.healthLargeGuide },
      }
    case 'embedding.behind':
      return {
        title: t.healthEmbeddingBehindTitle,
        body: fill(t.healthEmbeddingBehindBody, {
          waiting: count(num(ev.waiting), locale),
          done: count(num(ev.done), locale),
          total: count(num(ev.total), locale),
        }),
        points: [],
      }
    case 'embedding.paused':
      return {
        title: t.healthEmbeddingPausedTitle,
        body: fill(t.healthEmbeddingPausedBody, {
          waiting: count(num(ev.waiting), locale),
          reason:
            ev.reason === 'budget'
              ? t.healthEmbeddingReasonBudget
              : ev.reason === 'extension'
                ? t.healthEmbeddingReasonExtension
                : ev.reason === 'provider'
                  ? t.healthEmbeddingReasonProvider
                  : t.healthEmbeddingReasonOther,
        }),
        points: [],
      }
    case 'embedding.index':
      return {
        title: t.healthEmbeddingIndexTitle,
        body: fill(t.healthEmbeddingIndexBody, {
          vectors: count(num(ev.vectors), locale),
          exactRows: count(num(ev.exactRows), locale),
        }),
        points:
          ev.lastSearchMs === undefined
            ? []
            : [
                fill(t.healthEmbeddingIndexLatency, {
                  ms: count(num(ev.lastSearchMs), locale),
                }),
              ],
      }
    case 'search.slow': // M7-D09
      return {
        title: t.healthSearchSlowTitle,
        body: fill(t.healthSearchSlowBody, {
          rows: count(num(ev.rows), locale),
        }),
        points: [],
      }
    // M7-D17
    case 'links.hierarchy_candidate':
      return {
        title: t.healthHierarchyTitle,
        body: fill(t.healthHierarchyBody, {
          links: count(num(ev.links), locale),
        }),
        points: [],
      }
    case 'personal.candidate': {
      const kinds = [
        'email',
        'phone',
        'iban',
        'address',
        'national_id',
        'birthdate',
        'name',
        'sensitive',
      ]
      const labels = t.healthPersonalKinds.split('|')
      const by =
        ev.by === 'type'
          ? t.healthPersonalByType
          : ev.by === 'content'
            ? t.healthPersonalByContent
            : t.healthPersonalByName
      return {
        title: t.healthPersonalTitle,
        body: fill(t.healthPersonalBody, {
          kind: labels[Math.max(kinds.indexOf(String(ev.kind)), 0)] ?? '',
          by,
        }),
        points: [],
      }
    }
    case 'embedding.candidate':
      return {
        title: t.healthEmbeddingCandidateTitle,
        body: fill(t.healthEmbeddingCandidateBody, {
          chars: count(num(ev.averageChars), locale),
          records: count(num(ev.records), locale),
        }),
        points: [],
      }
    // M7-D15
    case 'table.converting':
      return {
        title: t.healthConvertingTitle,
        body: fill(t.healthConvertingBody, { percent: count(num(ev.percent), locale) }),
        points: [],
      }
    case 'table.timeseries_candidate':
      return {
        title: t.healthCandidateTitle,
        body: fill(t.healthCandidateBody, {
          rows: count(num(ev.rows), locale),
          inserts: count(num(ev.insertPercent), locale),
          queries: count(num(ev.queryPercent), locale),
          field: String(ev.timeField ?? ''),
        }),
        points:
          ev.daysToLarge === undefined
            ? []
            : [fill(t.healthCandidateSoon, { days: count(num(ev.daysToLarge), locale) })],
        link: { href: CONVERT_GUIDE, label: t.healthCandidateGuide },
      }
    case 'disk.growth':
      return {
        title: t.healthDiskTitle,
        body: fill(t.healthDiskBody, {
          rate: sizeOf(num(ev.bytesPerDay), locale),
          room: sizeOf(num(ev.roomBytes), locale),
          days: count(num(ev.days), locale),
          basedOn: count(num(ev.basedOnDays), locale),
        }),
        points: [],
      }
    // Findings of the time series, partition and index sources
    case 'summary.behind': {
      const state =
        ev.state === 'failed'
          ? t.healthSummaryStateFailed
          : ev.state === 'current'
            ? t.healthSummaryStateCurrent
            : t.healthSummaryStateFilling
      const points: string[] = []
      if (ev.error) points.push(fill(t.healthSummaryBehindFailed, { error: String(ev.error) }))
      if (ev.oldestPending)
        points.push(fill(t.healthSummaryBehindOldest, { when: day(ev.oldestPending, locale) }))
      return {
        title: t.healthSummaryBehindTitle,
        body: fill(t.healthSummaryBehindBody, {
          state,
          pending: count(num(ev.pendingRanges), locale),
        }),
        points,
      }
    }
    case 'retention.skipped': {
      const reason =
        ev.reason === 'summary_pending'
          ? t.healthRetentionSkippedSummary
          : t.healthRetentionSkippedConverting
      return {
        title: t.healthRetentionSkippedTitle,
        body: fill(t.healthRetentionSkippedBody, {
          since: day(ev.since, locale),
          runs: count(num(ev.runs), locale),
          days: count(num(ev.days), locale),
          reason,
        }),
        points: [],
      }
    }
    case 'retention.next_run':
      return {
        title: t.healthRetentionTitle,
        body: fill(t.healthRetentionBody, {
          partitions: count(num(ev.partitions), locale),
          records: count(num(ev.estimatedRecords), locale),
          size: sizeOf(num(ev.estimatedBytes), locale),
          days: count(num(ev.days), locale),
          from: day(ev.from, locale),
          to: day(ev.to, locale),
          nextRun: day(ev.nextRun, locale),
        }),
        points: [],
      }
    case 'disk.timeseries_growth':
      return {
        title: t.healthTsGrowthTitle,
        body: ev.settles
          ? fill(t.healthTsGrowthSettles, {
              rate: sizeOf(num(ev.bytesPerDay), locale),
              retention: count(num(ev.retentionDays), locale),
              size: sizeOf(num(ev.settlesAtBytes), locale),
            })
          : fill(t.healthTsGrowthNever, {
              rate: sizeOf(num(ev.bytesPerDay), locale),
              perYear: sizeOf(num(ev.bytesPerYear), locale),
            }),
        points: [],
      }
    case 'partitions.lock_budget':
      return {
        title: t.healthLockBudgetTitle,
        body: fill(t.healthLockBudgetBody, {
          relations: count(num(ev.relations), locale),
          partitions: count(num(ev.partitions), locale),
          percent: count(num(ev.sharePercent), locale),
          capacity: count(num(ev.capacity), locale),
          setting: String(ev.setting ?? 'max_locks_per_transaction'),
          current: count(num(ev.current), locale),
          suggested: count(num(ev.suggested), locale),
        }),
        points: [],
      }
    case 'index.missing':
      return {
        title: t.healthIndexMissingTitle,
        body: fill(t.healthIndexMissingBody, {
          uses: count(num(ev.uses), locale),
          avg: count(num(ev.avgMs), locale),
          max: count(num(ev.maxMs), locale),
          size: sizeOf(num(ev.estimatedIndexBytes), locale),
        }),
        points: ev.blocked
          ? [fill(t.healthIndexMissingBlocked, { reason: String(ev.blocked) })]
          : [],
        link: { href: INDEXES_GUIDE, label: t.healthIndexMissingGuide },
      }
    case 'index.unused':
      return {
        title: t.healthIndexUnusedTitle,
        body: fill(t.healthIndexUnusedBody, {
          size: sizeOf(num(ev.bytes), locale),
          days: count(num(ev.unusedDays), locale),
        }),
        points: ev.dropsOn
          ? [fill(t.healthIndexUnusedDrops, { when: day(ev.dropsOn, locale) })]
          : [],
        link: { href: INDEXES_GUIDE, label: t.healthIndexMissingGuide },
      }
    default:
      return {
        title: fill(t.healthFindingOther, { kind: f.kind }),
        body: '',
        points: evidenceLines(ev),
      }
  }
}

/** The name of a heavy job kind. */
export function jobKindLabel(kind: string, t: T): string {
  switch (kind) {
    case 'index.build':
      return t.healthJobKindIndex
    case 'embedding.backfill':
      return t.healthJobKindEmbedding
    case 'summary.refresh':
      return t.healthJobKindSummary
    case 'table.convert':
      return t.healthJobKindConvert
    case 'history.partition':
      return t.healthJobKindPartition
    default:
      return kind
  }
}
