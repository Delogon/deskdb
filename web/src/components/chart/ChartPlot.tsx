import { useMemo } from 'react'
import { type ChartData, type ChartSeries, type ChartType, niceScale } from '../../lib/chart'
import { SELECT_COLORS } from '../../lib/selectColors'

export const WIDTH = 800
export const HEIGHT = 320
export const MARGIN = { left: 60, right: 16, top: 12, bottom: 44 }

export const MARKERS = ['circle', 'square', 'triangle', 'diamond', 'cross', 'plus'] as const
export const DASHES = ['', '6 3', '2 3', '8 3 2 3', '', '6 3']
export const PATTERNS = ['solid', 'stripes', 'dots', 'lines', 'cross', 'bars'] as const

export function seriesColor(i: number): string {
  return SELECT_COLORS[i % SELECT_COLORS.length]?.hex ?? '#3b6ded'
}

export function Marker({
  shape,
  x,
  y,
  color,
}: {
  shape: string
  x: number
  y: number
  color: string
}) {
  const r = 3.5
  switch (shape) {
    case 'square':
      return <rect x={x - r} y={y - r} width={2 * r} height={2 * r} fill={color} />
    case 'triangle':
      return (
        <polygon
          points={`${x},${y - r - 1} ${x + r + 1},${y + r} ${x - r - 1},${y + r}`}
          fill={color}
        />
      )
    case 'diamond':
      return (
        <polygon
          points={`${x},${y - r - 1} ${x + r + 1},${y} ${x},${y + r + 1} ${x - r - 1},${y}`}
          fill={color}
        />
      )
    case 'cross':
      return (
        <path
          d={`M${x - r},${y - r}L${x + r},${y + r}M${x + r},${y - r}L${x - r},${y + r}`}
          stroke={color}
          strokeWidth={2}
          fill="none"
        />
      )
    case 'plus':
      return (
        <path
          d={`M${x - r - 1},${y}L${x + r + 1},${y}M${x},${y - r - 1}L${x},${y + r + 1}`}
          stroke={color}
          strokeWidth={2}
          fill="none"
        />
      )
    default:
      return <circle cx={x} cy={y} r={r} fill={color} />
  }
}

export function Patterns({ id, series }: { id: string; series: ChartSeries[] }) {
  const defs = []
  for (const [i, s] of series.entries()) {
    const color = seriesColor(i)
    const kind = PATTERNS[i % PATTERNS.length]
    const common = {
      id: `${id}-p${i}`,
      width: 8,
      height: 8,
      patternUnits: 'userSpaceOnUse' as const,
    }
    defs.push(
      <pattern key={s.key} {...common}>
        <rect width="8" height="8" fill={color} fillOpacity={kind === 'solid' ? 1 : 0.35} />
        {kind === 'stripes' ? (
          <path d="M-2,2L2,-2M0,8L8,0M6,10L10,6" stroke={color} strokeWidth="2" />
        ) : null}
        {kind === 'dots' ? <circle cx="4" cy="4" r="1.8" fill={color} /> : null}
        {kind === 'lines' ? <path d="M0,2H8M0,6H8" stroke={color} strokeWidth="1.5" /> : null}
        {kind === 'cross' ? <path d="M0,0L8,8M8,0L0,8" stroke={color} strokeWidth="1.5" /> : null}
        {kind === 'bars' ? <path d="M2,0V8M6,0V8" stroke={color} strokeWidth="1.5" /> : null}
      </pattern>,
    )
  }
  return <defs>{defs}</defs>
}

export interface Focus {
  series: number
  point: number
}

export function Plot({
  data,
  type,
  id,
  focus,
  onFocus,
  numberFormat,
  size,
}: {
  data: ChartData
  type: ChartType
  id: string
  focus: Focus | undefined
  onFocus: (focus: Focus | undefined) => void
  numberFormat: Intl.NumberFormat
  /** The drawing's own size, so that its text stays readable in a narrow place. */
  size?: { width: number; height: number }
}) {
  const { width, height } = size ?? { width: WIDTH, height: HEIGHT }
  const stacked = type === 'stackedBar'
  const bars = type === 'bar' || stacked
  const n = data.points.length
  const inner = { w: width - MARGIN.left - MARGIN.right, h: height - MARGIN.top - MARGIN.bottom }

  // Stacked bars add the series up, positives and negatives apart.
  const stacks = useMemo(
    () =>
      data.points.map((_, i) => {
        let pos = 0
        let neg = 0
        return data.series.map((s) => {
          const v = s.values[i] ?? 0
          if (v >= 0) {
            const base = pos
            pos += v
            return { from: base, to: pos }
          }
          const base = neg
          neg += v
          return { from: base, to: neg }
        })
      }),
    [data],
  )
  const scale = useMemo(() => {
    let lo = 0
    let hi = 0
    data.points.forEach((_, i) => {
      if (stacked) {
        for (const s of stacks[i] ?? []) {
          lo = Math.min(lo, s.from, s.to)
          hi = Math.max(hi, s.from, s.to)
        }
      } else {
        for (const s of data.series) {
          const v = s.values[i]
          if (v !== null && v !== undefined) {
            lo = Math.min(lo, v)
            hi = Math.max(hi, v)
          }
        }
      }
    })
    return niceScale(lo, hi)
  }, [data, stacked, stacks])
  const y = (v: number) =>
    MARGIN.top + inner.h - ((v - scale.min) / (scale.max - scale.min || 1)) * inner.h
  const band = inner.w / Math.max(n, 1)
  const cx = (i: number) => MARGIN.left + band * (i + 0.5)
  const step = Math.max(1, Math.ceil(n / Math.max(2, Math.floor(inner.w / 90))))
  const barWidth = stacked ? band * 0.7 : (band * 0.8) / Math.max(data.series.length, 1)

  return (
    <svg
      viewBox={`0 0 ${width} ${height}`}
      className="h-auto w-full"
      aria-hidden="true"
      focusable="false"
    >
      <Patterns id={id} series={data.series} />
      {scale.ticks.map((tick) => (
        <g key={tick}>
          <line
            x1={MARGIN.left}
            x2={width - MARGIN.right}
            y1={y(tick)}
            y2={y(tick)}
            stroke="var(--db-border)"
            strokeWidth={tick === 0 ? 1.5 : 0.5}
          />
          <text
            x={MARGIN.left - 6}
            y={y(tick) + 4}
            textAnchor="end"
            fontSize="11"
            fill="var(--db-text-muted)"
          >
            {numberFormat.format(tick)}
          </text>
        </g>
      ))}
      {data.points.map((p, i) =>
        i % step === 0 ? (
          <text
            key={p.key}
            x={cx(i)}
            y={height - MARGIN.bottom + 16}
            textAnchor="middle"
            fontSize="11"
            fill="var(--db-text-muted)"
          >
            {p.label.length > 16 ? `${p.label.slice(0, 15)}…` : p.label}
          </text>
        ) : null,
      )}
      {focus ? (
        <rect
          x={MARGIN.left + band * focus.point}
          y={MARGIN.top}
          width={band}
          height={inner.h}
          fill="var(--db-accent)"
          fillOpacity={0.1}
        />
      ) : null}
      {data.series.map((s, si) => {
        const color = seriesColor(si)
        if (bars) {
          return (
            <g key={s.key}>
              {s.values.map((v, i) => {
                if (v === null) return null
                const seg = stacks[i]?.[si]
                const top = stacked && seg ? y(Math.max(seg.from, seg.to)) : y(Math.max(v, 0))
                const bottom = stacked && seg ? y(Math.min(seg.from, seg.to)) : y(Math.min(v, 0))
                const x = stacked
                  ? cx(i) - barWidth / 2
                  : MARGIN.left + band * i + band * 0.1 + barWidth * si
                return (
                  <rect
                    key={data.points[i]?.key ?? i}
                    x={x}
                    y={top}
                    width={Math.max(barWidth - 1, 1)}
                    height={Math.max(bottom - top, 1)}
                    fill={`url(#${id}-p${si})`}
                    stroke={color}
                    strokeWidth={1}
                  />
                )
              })}
            </g>
          )
        }
        const pts = s.values
          .map((v, i) => (v === null ? null : { x: cx(i), y: y(v), i }))
          .filter((p): p is { x: number; y: number; i: number } => p !== null)
        const line = pts.map((p, k) => `${k === 0 ? 'M' : 'L'}${p.x},${p.y}`).join('')
        return (
          <g key={s.key}>
            {type === 'area' && pts.length > 0 ? (
              <path
                d={`${line}L${pts[pts.length - 1]?.x},${y(0)}L${pts[0]?.x},${y(0)}Z`}
                fill={`url(#${id}-p${si})`}
                fillOpacity={0.6}
              />
            ) : null}
            <path
              d={line}
              fill="none"
              stroke={color}
              strokeWidth={2}
              strokeDasharray={DASHES[si % DASHES.length]}
            />
            {n <= 60
              ? pts.map((p) => (
                  <Marker
                    key={p.i}
                    shape={MARKERS[si % MARKERS.length] ?? 'circle'}
                    x={p.x}
                    y={p.y}
                    color={color}
                  />
                ))
              : null}
          </g>
        )
      })}
      {focus && data.series[focus.series]?.values[focus.point] != null ? (
        <circle
          cx={cx(focus.point)}
          cy={y(data.series[focus.series]?.values[focus.point] ?? 0)}
          r={7}
          fill="none"
          stroke="var(--db-text)"
          strokeWidth={2}
        />
      ) : null}
      {data.points.map((p, i) => (
        // biome-ignore lint/a11y/noStaticElementInteractions: hovering reads a point; the keyboard does the same through the chart's arrow keys
        <rect
          key={`hit-${p.key}`}
          x={MARGIN.left + band * i}
          y={MARGIN.top}
          width={band}
          height={inner.h}
          fill="transparent"
          onMouseMove={() => onFocus({ series: focus?.series ?? 0, point: i })}
          onMouseLeave={() => onFocus(undefined)}
        />
      ))}
    </svg>
  )
}

export function Legend({ data, type, id }: { data: ChartData; type: ChartType; id: string }) {
  const bars = type === 'bar' || type === 'stackedBar'
  return (
    <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs">
      {data.series.map((s, i) => (
        <li key={s.key} className="inline-flex items-center gap-1.5">
          <svg width="22" height="12" aria-hidden="true" focusable="false">
            {bars ? (
              <rect width="22" height="12" fill={`url(#${id}-p${i})`} stroke={seriesColor(i)} />
            ) : (
              <>
                <line
                  x1="0"
                  x2="22"
                  y1="6"
                  y2="6"
                  stroke={seriesColor(i)}
                  strokeWidth="2"
                  strokeDasharray={DASHES[i % DASHES.length]}
                />
                <Marker
                  shape={MARKERS[i % MARKERS.length] ?? 'circle'}
                  x={11}
                  y={6}
                  color={seriesColor(i)}
                />
              </>
            )}
          </svg>
          {s.name}
        </li>
      ))}
    </ul>
  )
}
