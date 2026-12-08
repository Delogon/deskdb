import type { GridColumn } from '@deskdb/grid'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import * as generated from '../lib/api/generated'
import type { ChartSettings } from '../lib/chart'
import { I18nProvider } from '../lib/i18n'
import ChartView from './ChartView'

vi.mock('../lib/api/generated', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/api/generated')>()
  return { ...actual, aggregateRecords: vi.fn() }
})
const sdk = vi.mocked(generated)

const fields: GridColumn[] = [
  { id: 'when', name: 'Taken', type: 'dateTime' },
  {
    id: 'kind',
    name: 'Kind',
    type: 'singleSelect',
    options: {
      options: [
        { id: 'k1', name: 'Temp' },
        { id: 'k2', name: 'Load' },
      ],
    },
  },
  { id: 'value', name: 'Value', type: 'number' },
]

function answer(groups: object[]) {
  return {
    data: { groups, truncated: false },
    error: undefined,
    request: new Request('http://x', { method: 'POST' }),
    response: new Response(null, { status: 200 }),
  } as never
}

const byKind: ChartSettings = {
  type: 'bar',
  x: { fieldId: 'kind' },
  y: [{ operator: 'count' }, { operator: 'sum', fieldId: 'value' }],
}

function renderChart(config: ChartSettings | undefined, locked = false) {
  const onConfigChange = vi.fn()
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={client}>
      <I18nProvider>
        <ChartView
          name="Readings"
          tableId="t1"
          viewId="v1"
          fields={fields}
          config={config}
          locked={locked}
          onConfigChange={onConfigChange}
          onOpen={() => {}}
        />
      </I18nProvider>
    </QueryClientProvider>,
  )
  return { onConfigChange }
}

beforeEach(() => {
  sdk.aggregateRecords.mockReset()
  sdk.aggregateRecords.mockResolvedValue(
    answer([
      { values: ['k1'], count: 5, metrics: [5, 40] },
      { values: ['k2'], count: 2, metrics: [2, 10] },
    ]),
  )
})

describe('ChartView', () => {
  it('asks the aggregate for the configured numbers and summarizes them in words', async () => {
    renderChart(byKind)
    const summary = await screen.findByTestId('chart-summary')
    expect(summary.textContent).toContain('2 points from Temp to Load')
    expect(summary.textContent).toContain('Highest: 40 (sum(Value), Temp)')
    expect(summary.textContent).toContain('Lowest: 2 (count, Load)')
    const body = sdk.aggregateRecords.mock.calls[0]?.[0]?.body
    expect(body?.groupBy).toEqual([{ fieldId: 'kind' }])
    expect(body?.metrics).toEqual([{ operator: 'count' }, { operator: 'sum', fieldId: 'value' }])
    expect(screen.getByRole('application').getAttribute('aria-label')).toContain('2 points')
  })

  it('shows the same numbers as a table', async () => {
    renderChart(byKind)
    await screen.findByTestId('chart-summary')
    fireEvent.click(screen.getByRole('button', { name: 'Show as table' }))
    const table = screen.getByRole('table')
    expect(table.textContent).toContain('Temp')
    const cells = Array.from(table.querySelectorAll('tbody td')).map((c) => c.textContent)
    expect(cells).toEqual(['Temp', '5', '40', 'Load', '2', '10'])
    expect(screen.getByRole('button', { name: 'Show as chart' })).toBeTruthy()
  })

  it('reaches the points with the arrow keys and reads each one out', async () => {
    renderChart(byKind)
    await screen.findByTestId('chart-summary')
    const chart = screen.getByRole('application')
    chart.focus()
    fireEvent.keyDown(chart, { key: 'ArrowRight' })
    expect(screen.getByRole('status').textContent).toBe('count, Temp: 5')
    fireEvent.keyDown(chart, { key: 'ArrowRight' })
    expect(screen.getByRole('status').textContent).toBe('count, Load: 2')
    fireEvent.keyDown(chart, { key: 'ArrowDown' })
    expect(screen.getByRole('status').textContent).toBe('sum(Value), Load: 10')
    fireEvent.keyDown(chart, { key: 'Escape' })
    expect(screen.getByRole('status').textContent).toBe('')
  })

  it('draws series with markers or patterns, not colour alone', async () => {
    renderChart({ ...byKind, type: 'line' })
    await screen.findByTestId('chart-summary')
    expect(document.querySelectorAll('pattern').length).toBeGreaterThan(1)
    expect(document.querySelector('rect[width="7"]')).toBeTruthy() // a square marker of the second series
    expect(document.querySelector('circle')).toBeTruthy()
  })

  it('says so instead of drawing when a field is hidden', () => {
    renderChart({ type: 'line', x: { fieldId: 'secret' }, y: [{ operator: 'count' }] }, true)
    expect(screen.getByRole('status').textContent).toContain('hidden from you')
    expect(sdk.aggregateRecords).not.toHaveBeenCalled()
    renderChart(
      { type: 'line', x: { fieldId: 'kind' }, y: [{ operator: 'sum', fieldId: 'salary' }] },
      true,
    )
    expect(sdk.aggregateRecords).not.toHaveBeenCalled()
  })

  it('shows what the server refuses in its own words', async () => {
    sdk.aggregateRecords.mockResolvedValue({
      data: undefined,
      error: {
        title: 'Unprocessable Entity',
        status: 422,
        detail: "More than 2000 groups: use the bucket 'hour'",
      },
      request: new Request('http://x', { method: 'POST' }),
      response: new Response(null, { status: 422 }),
    } as never)
    renderChart(byKind)
    expect((await screen.findByRole('alert')).textContent).toContain("bucket 'hour'")
  })

  it('buckets a date axis automatically, within the chosen range, in a time zone', async () => {
    sdk.aggregateRecords.mockResolvedValue(
      answer([
        { values: ['2026-03-28T23:00:00Z'], count: 1, metrics: [1] },
        { values: ['2026-03-29T22:00:00Z'], count: 0, metrics: [0] },
      ]),
    )
    renderChart({
      type: 'line',
      x: { fieldId: 'when', bucket: 'auto', timeZone: 'Europe/Berlin' },
      y: [{ operator: 'count' }],
      range: { preset: 'week' },
    })
    const summary = await screen.findByTestId('chart-summary')
    expect(summary.textContent).toContain('from 3/29/26, 12:00 AM to 3/30/26, 12:00 AM')
    const body = sdk.aggregateRecords.mock.calls[0]?.[0]?.body
    expect(body?.groupBy?.[0]).toMatchObject({
      fieldId: 'when',
      bucket: 'hour',
      timeZone: 'Europe/Berlin',
      fill: true,
    })
    expect(body?.filter?.operator).toBe('and')
    // A longer range gets a coarser bucket.
    fireEvent.click(screen.getByRole('button', { name: 'Last year' }))
    await waitFor(() => {
      const last = sdk.aggregateRecords.mock.calls.at(-1)?.[0]?.body
      expect(last?.groupBy?.[0]).toMatchObject({ bucket: 'day' })
    })
  })

  it('offers the settings to someone who may edit, and saves them', () => {
    const { onConfigChange } = renderChart(undefined)
    fireEvent.change(screen.getByLabelText('Horizontal axis (x)'), { target: { value: 'kind' } })
    fireEvent.click(screen.getByRole('button', { name: 'Apply' }))
    expect(onConfigChange).toHaveBeenCalledWith({
      type: 'bar',
      x: { fieldId: 'kind' },
      y: [{ operator: 'count' }],
    })
  })

  it('previews a new chart from the unsaved settings, with a line for dates and bars for a category', async () => {
    const { onConfigChange } = renderChart(undefined)
    // The first valid settings (the date field) already draw a chart.
    expect(await screen.findByTestId('chart-summary')).toBeTruthy()
    expect((screen.getByLabelText('Chart type') as HTMLSelectElement).value).toBe('line')
    fireEvent.change(screen.getByLabelText('Horizontal axis (x)'), { target: { value: 'kind' } })
    expect((screen.getByLabelText('Chart type') as HTMLSelectElement).value).toBe('bar')
    await waitFor(() => {
      const last = sdk.aggregateRecords.mock.calls.at(-1)?.[0]?.body
      expect(last?.groupBy?.[0]).toMatchObject({ fieldId: 'kind' })
    })
    expect(onConfigChange).not.toHaveBeenCalled()
  })

  it('keeps a chosen chart type when the x axis changes', () => {
    renderChart(undefined)
    fireEvent.change(screen.getByLabelText('Chart type'), { target: { value: 'area' } })
    fireEvent.change(screen.getByLabelText('Horizontal axis (x)'), { target: { value: 'kind' } })
    expect((screen.getByLabelText('Chart type') as HTMLSelectElement).value).toBe('area')
  })

  it('tells someone who may not edit that the chart is not set up', () => {
    renderChart(undefined, true)
    expect(screen.getByText('This chart is not set up yet.')).toBeTruthy()
  })

  it('downloads the numbers as CSV', async () => {
    const create = vi.fn(() => 'blob:x')
    Object.assign(URL, { createObjectURL: create, revokeObjectURL: vi.fn() })
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    renderChart(byKind)
    await screen.findByTestId('chart-summary')
    fireEvent.click(screen.getByRole('button', { name: 'Download CSV' }))
    expect(create).toHaveBeenCalledOnce()
    expect(click).toHaveBeenCalled()
    const blob = (create.mock.calls[0] as unknown as [Blob])[0]
    expect(await blob.text()).toBe('Kind,count,sum(Value)\r\nTemp,5,40\r\nLoad,2,10\r\n')
  })
})
