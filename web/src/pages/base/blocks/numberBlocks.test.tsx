// @vitest-environment jsdom
import { fireEvent, render, screen, within } from '@testing-library/react'
import axe from 'axe-core'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { I18nProvider } from '../../../lib/i18n'
import ChartBlock from './chart'
import MetricBlock from './metric'
import { writeNumber } from './metricFormat'
import type { BlockComponentProps } from './types'

const block = { id: 'b1', type: 'chart', x: 0, y: 0, w: 6, h: 6, props: {} }

function host<T extends 'chart' | 'metric'>(
  props: Record<string, unknown>,
  result: Record<string, unknown>,
) {
  return {
    block,
    props,
    result: { ok: true, ...result },
    variables: {},
    setVariable: () => {},
    refresh: () => {},
    canEdit: false,
  } as unknown as BlockComponentProps<T>
}

const show = (element: ReactNode) => render(<I18nProvider>{element}</I18nProvider>)

const chart = {
  tableId: 't1',
  x: {
    id: 'status',
    name: 'Status',
    type: 'singleSelect',
    options: { options: [{ id: 'o', name: 'Open' }] },
  },
  values: [{ operator: 'count' }],
  groups: [
    { values: ['o'], count: 3, metrics: [3] },
    { values: [null], count: 0, metrics: [null], countHidden: true },
  ],
}

describe('the chart block', () => {
  it('draws with the table as its alternative', async () => {
    const { container } = show(
      <ChartBlock {...host<'chart'>({ title: 'Per status', type: 'bar' }, chart)} />,
    )
    expect(screen.getByTestId('chart-summary').textContent).toContain('count by Status')
    fireEvent.click(screen.getByRole('button', { name: 'Show as table' }))
    const rows = within(screen.getByRole('table')).getAllByRole('row')
    // A group that is too small to show is empty, not 0.
    expect(rows.map((row) => row.textContent)).toEqual(['Statuscount', 'Open3', '(empty)'])
    expect(screen.getByText('Groups too small to show are left out.')).toBeTruthy()
    expect((await axe.run(container)).violations).toEqual([])
  })

  it('reads the slices of a pie with the keyboard', () => {
    show(<ChartBlock {...host<'chart'>({ title: 'Share', type: 'pie' }, chart)} />)
    fireEvent.keyDown(screen.getByRole('application'), { key: 'ArrowRight' })
    expect(screen.getByRole('status').textContent).toBe('count, Open: 3')
    expect(screen.getByRole('list').textContent).toBe('Open: 3 (100%)')
  })

  it('draws an average that no float holds exactly', () => {
    const average = { values: ['o'], count: 3, metrics: ['\u00002273.928571428571428571'] }
    show(
      <ChartBlock
        {...host<'chart'>(
          { title: 'Mean' },
          {
            ...chart,
            values: [{ operator: 'average', field: { id: 'a', name: 'Amount', type: 'number' } }],
            groups: [average],
          },
        )}
      />,
    )
    expect(screen.getByTestId('chart-summary').textContent).toContain('Highest: 2,273.93')
  })

  it('says when there is nothing', () => {
    show(<ChartBlock {...host<'chart'>({}, { ...chart, groups: [] })} />)
    expect(screen.getByRole('status').textContent).toBe('No records in this range.')
  })
})

describe('the metric block', () => {
  const format = { style: 'number' }

  it('abbreviates a large number, keeps the full one and shows the change', () => {
    show(
      <MetricBlock
        {...host<'metric'>(
          { label: 'Sales' },
          { value: 1_200_000, format, previous: { value: 1_000_000 }, period: 'month' },
        )}
      />,
    )
    expect(screen.getByTitle('1,200,000').textContent).toBe('1.2M1,200,000')
    expect(screen.getByText('+200K (+20%)')).toBeTruthy()
    expect(screen.getByTitle('1,000,000').textContent).toBe('previous month: 1M')
  })

  it('says over for a capped count and compares nothing with it', () => {
    show(
      <MetricBlock
        {...host<'metric'>(
          { label: 'Open' },
          { value: 10_000, countKind: 'capped', format, previous: { value: 5 } },
        )}
      />,
    )
    expect(screen.getByTitle('over 10,000')).toBeTruthy()
    expect(screen.queryByText(/\+/)).toBeNull()
  })

  it('writes currency, percent and duration', () => {
    const write = (value: number, f: Parameters<typeof writeNumber>[1]) =>
      writeNumber(value, f, 'en').short
    expect(write(12.5, { style: 'currency', currency: 'EUR', precision: 2 })).toBe('€12.50')
    expect(write(12, { style: 'percent' })).toBe('12%')
    expect(write(93_784, { style: 'duration' })).toBe('1 day 2 hr')
    expect(write(0, { style: 'duration' })).toBe('0 sec')
  })
})
