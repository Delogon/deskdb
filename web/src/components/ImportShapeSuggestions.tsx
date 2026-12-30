// What the import preview noticed about the shape of the file: a time
// series, a hierarchy. Each is a proposal with its reasons and limits; nothing
// is chosen until the person says so.

import type { ImportReasonView, ImportSuggestions } from '../lib/api/generated'
import { fill, useI18n } from '../lib/i18n'
import { everyText } from '../lib/shapeHint'
import { RelationImportNotes } from './RelationImportNotes'

export interface ShapeChoice {
  timeSeries?: { tableName: string }
  hierarchy?: { fieldName: string }
}

interface Props {
  tableId?: string
  suggestions: ImportSuggestions | undefined
  headers: readonly string[]
  choice: ShapeChoice
  onChange: (choice: ShapeChoice) => void
  /** The import mode: a parent column needs append or replace. */
  mode: 'append' | 'replace' | 'upsert'
  /** The proposed name of a new time series table. */
  defaultTableName: string
}

const ctrl =
  'w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1.5 text-xs text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'

/** The sentence of one reason. */
function reasonText(
  r: ImportReasonView,
  t: ReturnType<typeof useI18n>['t'],
  locale: string,
): string {
  const v = r.values ?? {}
  const n = (key: string) => new Intl.NumberFormat(locale).format(Math.round(v[key] ?? 0))
  switch (r.code) {
    case 'rows':
      return fill(t.shapeReasonRows, { rows: n('rows') })
    case 'time_complete':
      return t.shapeReasonTimeComplete
    case 'forward':
      return fill(t.shapeReasonForward, { percent: n('percent') })
    case 'interval':
      return fill(t.shapeReasonInterval, {
        series: n('series'),
        every: everyText(v.seconds ?? 0, locale),
        regular: n('regularPercent'),
      })
    case 'measures':
      return fill(t.shapeReasonMeasures, { count: n('count') })
    case 'series':
      return fill(t.shapeReasonSeries, {
        series: n('series'),
        perSeries: n('perSeries'),
      })
    case 'hierarchy_matched':
      return fill(t.shapeReasonHierarchyMatched, {
        withParent: n('withParent'),
        rows: n('rows'),
      })
    case 'hierarchy_roots':
      return fill(t.shapeReasonHierarchyRoots, { roots: n('roots') })
    case 'hierarchy_missing':
      return fill(t.shapeReasonHierarchyMissing, {
        missing: n('missing'),
        ambiguous: n('ambiguous'),
      })
    case 'hierarchy_depth':
      return fill(t.shapeReasonHierarchyDepth, { depth: n('depth') })
    case 'hierarchy_loop':
      return fill(t.shapeReasonHierarchyLoop, { rows: n('rows') })
    default:
      return r.code
  }
}

export function ImportShapeSuggestions({
  suggestions,
  headers,
  tableId,
  choice,
  onChange,
  mode,
  defaultTableName,
}: Props) {
  const { t, locale } = useI18n()
  const ts = suggestions?.timeSeries
  const h = suggestions?.hierarchy
  const references = suggestions?.references ?? []
  if (!ts && !h && references.length === 0) return null
  const names = (cols: readonly number[]) =>
    cols.length ? cols.map((i) => headers[i] ?? '').join(', ') : t.shapeNone
  const box =
    'space-y-2 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3 text-xs'
  return (
    <div className="space-y-2" data-testid="shape-suggestions">
      <RelationImportNotes references={references} headers={headers} tableId={tableId} />
      {ts ? (
        <section className={box} aria-label={t.shapeTimeSeriesTitle}>
          <h3 className="text-sm font-semibold">{t.shapeTimeSeriesTitle}</h3>
          <p>{t.shapeTimeSeriesLead}</p>
          <ul className="list-disc space-y-0.5 pl-4">
            {ts.reasons.map((r) => (
              <li key={r.code}>{reasonText(r, t, locale)}</li>
            ))}
          </ul>
          <p>
            {fill(t.shapeTimeSeriesFields, {
              time: headers[ts.timeColumn] ?? '',
              series: names(ts.seriesColumns),
              measures: names(ts.measureColumns),
            })}
          </p>
          <details>
            <summary className="cursor-pointer font-medium">{t.shapeLimitsTitle}</summary>
            <ul className="mt-1 list-disc space-y-0.5 pl-4">
              <li>{t.shapeLimitTime}</li>
              <li>{t.shapeLimitLinks}</li>
              <li>{t.shapeLimitHistory}</li>
              <li>{t.shapeLimitFixed}</li>
            </ul>
          </details>
          <label className="flex items-center gap-2 font-medium">
            <input
              type="checkbox"
              checked={Boolean(choice.timeSeries)}
              disabled={mode !== 'append'}
              onChange={(e) =>
                onChange({
                  ...choice,
                  timeSeries: e.target.checked ? { tableName: defaultTableName } : undefined,
                  hierarchy: e.target.checked ? undefined : choice.hierarchy,
                })
              }
            />
            {t.shapeTimeSeriesUse}
          </label>
          {choice.timeSeries ? (
            <label className="block font-medium">
              {t.shapeTimeSeriesName}
              <input
                className={`${ctrl} mt-1`}
                maxLength={120}
                value={choice.timeSeries.tableName}
                onChange={(e) =>
                  onChange({
                    ...choice,
                    timeSeries: { tableName: e.target.value },
                  })
                }
              />
            </label>
          ) : null}
        </section>
      ) : null}
      {h ? (
        <section className={box} aria-label={t.shapeHierarchyTitle}>
          <h3 className="text-sm font-semibold">{t.shapeHierarchyTitle}</h3>
          <p>
            {fill(t.shapeHierarchyLead, {
              parent: headers[h.parentColumn] ?? '',
              key: headers[h.keyColumn] ?? '',
            })}
          </p>
          <ul className="list-disc space-y-0.5 pl-4">
            {h.reasons.map((r) => (
              <li key={r.code}>{reasonText(r, t, locale)}</li>
            ))}
          </ul>
          {h.loop ? (
            <p role="alert" className="text-[var(--db-danger)]">
              {fill(t.shapeHierarchyLoop, {
                rows: (h.loopRows ?? []).join(', '),
              })}
            </p>
          ) : (
            <>
              <label className="flex items-center gap-2 font-medium">
                <input
                  type="checkbox"
                  checked={Boolean(choice.hierarchy)}
                  disabled={mode === 'upsert' || Boolean(choice.timeSeries)}
                  onChange={(e) =>
                    onChange({
                      ...choice,
                      hierarchy: e.target.checked
                        ? {
                            fieldName: choice.hierarchy?.fieldName ?? headers[h.parentColumn] ?? '',
                          }
                        : undefined,
                    })
                  }
                />
                {fill(t.shapeHierarchyUse, {
                  parent: headers[h.parentColumn] ?? '',
                })}
              </label>
              {mode === 'upsert' ? <p>{t.shapeHierarchyUpsert}</p> : null}
              {choice.hierarchy ? (
                <label className="block font-medium">
                  {t.shapeHierarchyField}
                  <input
                    className={`${ctrl} mt-1`}
                    maxLength={120}
                    value={choice.hierarchy.fieldName}
                    onChange={(e) =>
                      onChange({
                        ...choice,
                        hierarchy: { fieldName: e.target.value },
                      })
                    }
                  />
                </label>
              ) : null}
            </>
          )}
        </section>
      ) : null}
    </div>
  )
}
