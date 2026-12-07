import { describe, expect, it } from 'vitest'
import type { FindingView } from '../lib/api/tableHealth'
import { de } from '../locales/de'
import { en } from '../locales/en'
import { describeFinding } from './tableHealthText'

const finding = (kind: string, evidence: Record<string, unknown>): FindingView =>
  ({ kind, severity: 'info', fields: [], dismissed: false, evidence }) as FindingView

const cases: [string, Record<string, unknown>][] = [
  [
    'summary.behind',
    { state: 'failed', pendingRanges: 3, error: 'x', oldestPending: '2026-11-01T00:00:00Z' },
  ],
  [
    'retention.next_run',
    {
      days: 30,
      partitions: 4,
      estimatedRecords: 1000,
      estimatedBytes: 5000,
      from: '2026-01-01T00:00:00Z',
      to: '2026-02-01T00:00:00Z',
      nextRun: '2026-12-08T03:00:00Z',
    },
  ],
  [
    'disk.timeseries_growth',
    { settles: true, bytesPerDay: 1000, retentionDays: 30, settlesAtBytes: 40000 },
  ],
  ['disk.timeseries_growth', { settles: false, bytesPerDay: 1000, bytesPerYear: 365000 }],
  [
    'partitions.lock_budget',
    {
      relations: 900,
      partitions: 800,
      capacity: 1600,
      sharePercent: 56,
      setting: 'max_locks_per_transaction',
      current: 64,
      suggested: 128,
    },
  ],
  [
    'index.missing',
    { uses: 40, avgMs: 120.5, maxMs: 900, estimatedIndexBytes: 1e6, blocked: 'needs a click' },
  ],
  ['index.unused', { unusedDays: 90, bytes: 2e6, dropsOn: '2027-01-01' }],
]

describe('describeFinding', () => {
  it.each(cases)(
    'has words for %s in English and German, without leftover placeholders',
    (kind, ev) => {
      for (const t of [en, de]) {
        const text = describeFinding(finding(kind, ev), t, 'en')
        expect(text.title).not.toContain(kind)
        const all = [text.title, text.body, ...text.points].join(' ')
        expect(all).not.toMatch(/\{\w+\}/)
        expect(text.body).not.toBe('')
      }
    },
  )

  it('keeps a kind without words visible', () => {
    const text = describeFinding(finding('x.unknown', { a: 1 }), en, 'en')
    expect(text.title).toContain('x.unknown')
    expect(text.points).toEqual(['a: 1'])
  })
})
