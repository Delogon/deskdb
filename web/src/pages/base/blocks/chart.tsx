import { Table2 } from 'lucide-react'
import { useState } from 'react'
import { ChartFigure } from '../../../components/chart/ChartFigure'
import { bucketName } from '../../../components/chart/shared'
import { Button } from '../../../components/ui'
import type { AggregateGroupAnswer } from '../../../lib/api/generated'
import {
  type AxisField,
  type Bucket,
  buildChart,
  type ChartSettings,
  type FigureType,
  metricLabel,
  type Operator,
} from '../../../lib/chart'
import { fill, useI18n } from '../../../lib/i18n'
import { usePageText } from '../../../locales/pages'
import type { BlockComponentProps } from './types'

export const hasData = true
/**
 * The block makes its own card: at least its rows, the drawing fitted into what
 * the title and the legend leave, and higher only where a legend does not fit.
 */
export const grows = true

interface ChartResult {
  groups?: AggregateGroupAnswer[]
  truncated?: boolean
  bucket?: Bucket
  timeZone?: string
  x: AxisField
  split?: AxisField
  values: Array<{ operator: Operator; field?: AxisField }>
}

export default function ChartBlock({ props, result }: BlockComponentProps<'chart'>) {
  const { t, locale } = useI18n()
  const text = usePageText()
  const [asTable, setAsTable] = useState(false)
  const answer = result as unknown as ChartResult
  const type: FigureType = props.type ?? 'bar'
  const title = props.title || answer.x.name
  const metrics = answer.values.map((v) => ({ operator: v.operator, fieldId: v.field?.id }))
  const fields = answer.values.map((v) => v.field)
  const settings: ChartSettings = {
    type: type === 'pie' ? 'bar' : type,
    x: { fieldId: answer.x.id },
    y: metrics,
  }
  const groups = answer.groups ?? []
  const data = buildChart(groups, settings, answer.x, answer.split, fields, answer.bucket, {
    locale,
    timeZone: answer.timeZone || 'UTC',
    empty: t.chartEmptyValue,
    other: t.chartOtherSeries,
    quarter: t.chartQuarterPrefix,
    weekOf: t.chartWeekOf,
    yes: text.pageChartYes,
    no: text.pageChartNo,
  })
  const notes = [
    answer.bucket
      ? fill(t.chartBucketUsed, {
          bucket: bucketName(t, answer.bucket),
          zone: answer.timeZone ?? 'UTC',
        })
      : '',
    answer.truncated ? text.pageChartTruncated : '',
    groups.some((g) => g.countHidden) ? text.pageChartHidden : '',
  ].filter(Boolean)
  const toggle = asTable ? t.chartShowChart : t.chartShowTable

  return (
    <div className="flex min-h-[var(--height)] flex-1 flex-col gap-2 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] p-3">
      <div className="flex items-start gap-2">
        <p className="min-w-0 grow break-words text-sm font-semibold">{title}</p>
        <Button
          variant="quiet"
          className="shrink-0"
          aria-label={toggle}
          title={toggle}
          aria-pressed={asTable}
          onClick={() => setAsTable(!asTable)}
        >
          <Table2 aria-hidden="true" className="h-4 w-4" />
        </Button>
      </div>
      {data.points.length === 0 ? (
        <p role="status" className="text-sm text-[var(--db-text-muted)]">
          {t.chartNoData}
        </p>
      ) : (
        <ChartFigure
          data={data}
          type={type}
          typeLabel={
            {
              bar: t.chartTypeBar,
              stackedBar: t.chartTypeStackedBar,
              line: t.chartTypeLine,
              area: t.chartTypeArea,
              pie: text.pageChartPie,
            }[type]
          }
          numbers={metrics.map((m, i) => metricLabel(m, fields[i])).join(', ')}
          name={title}
          xName={answer.x.name}
          asTable={asTable}
          fit
        />
      )}
      {notes.map((note) => (
        <p key={note} className="text-xs text-[var(--db-text-muted)]">
          {note}
        </p>
      ))}
    </div>
  )
}
