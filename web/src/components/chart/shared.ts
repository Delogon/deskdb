import type { Bucket } from '../../lib/chart'
import type { Messages } from '../../lib/i18n'

export const control =
  'inline-flex min-h-8 items-center justify-center gap-1 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-65'
export function browserTimeZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  } catch {
    return 'UTC'
  }
}

export function bucketName(t: Messages, bucket: Bucket | 'auto'): string {
  return {
    auto: t.chartBucketAuto,
    minute: t.chartBucketMinute,
    hour: t.chartBucketHour,
    day: t.chartBucketDay,
    week: t.chartBucketWeek,
    month: t.chartBucketMonth,
    quarter: t.chartBucketQuarter,
    year: t.chartBucketYear,
  }[bucket]
}
