import type { GridColumn, GridRow } from '@deskdb/grid'
import { Grid } from '@deskdb/grid'
import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'

const columns: GridColumn[] = [{ id: 'name', name: 'Name', type: 'text', isPrimary: true }]
const rows: GridRow[] = [{ id: 'r1', values: { name: 'Alpha' } }]

describe('the record count of the grid footer', () => {
  it('shows the text of an estimate or a capped count instead of the number', () => {
    render(
      <Grid
        columns={columns}
        rows={rows}
        totalCount={2_100_000}
        totalText="about 2.1 million"
        totalTitle="An estimate"
        labels={{ recordCount: 'records' }}
        initialRect={{ width: 800, height: 400 }}
      />,
    )
    const count = screen.getByText('1 / about 2.1 million records')
    expect(count.getAttribute('title')).toBe('An estimate')
  })

  it('shows the number of an exact count', () => {
    render(
      <Grid
        columns={columns}
        rows={rows}
        totalCount={1234}
        initialRect={{ width: 800, height: 400 }}
      />,
    )
    expect(screen.getByText('1 / 1,234')).toBeTruthy()
  })
})
