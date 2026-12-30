// @vitest-environment jsdom
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Table } from '../../../lib/api/generated'
import type { PageBlock, PageVariable } from '../../../lib/api/pages'
import { en } from '../../../locales/pages/en'
import { sizeOf, startProps } from './defaults'
import { alternatives, visibleWhen } from './hints'
import { labelOf } from './SchemaForm'
import type { PropSchema } from './schema'
import { block, catalogue, openEditor, startServer } from './testing'
import { tables } from './testMocks'

vi.mock('../../../components/AppShell', async () => ({
  AppShell: (await import('./testMocks')).AppShell,
}))
vi.mock('../TableTabBar', () => ({ TableTabBar: () => <nav aria-label="Tables">tabs</nav> }))
vi.mock('../../../lib/realtime-context', async () => (await import('./testMocks')).realtime)
vi.mock('../../../lib/api/queries', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../../lib/api/queries')>()),
  ...(await import('./testMocks')).queries(),
}))

const all = tables as unknown as Table[]
const variables: PageVariable[] = [
  { name: 'order', type: 'record', tableId: 'orders' },
  { name: 'product', type: 'record', tableId: 'products' },
  { name: 'who', type: 'person' },
]
const panel = () => within(screen.getByRole('complementary', { name: 'Properties' }))

/** A new block of the kind, as the editor adds it. */
function fresh(type: string): PageBlock {
  const schema = catalogue.find((info) => info.name === type)?.schema as PropSchema
  const table = all.find(({ id }) => id === (type === 'totals' ? 'products' : 'orders'))
  const variable = type === 'filter' ? variables[2] : variables[type === 'totals' ? 1 : 0]
  const [w, h] = sizeOf(type)
  return block(
    'b1',
    type,
    [0, 0, w, h],
    startProps({ type, schema, table, tables: all, variable, text: en }),
  )
}

async function open(first: PageBlock) {
  const server = startServer([first], variables)
  await openEditor()
  fireEvent.click(await screen.findByRole('button', { name: /^Move/ }))
  return {
    server,
    /** What a save writes. */
    saved: async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Save' }))
      await waitFor(() => expect(server.page.version).toBeGreaterThan(1))
      return server.page.document.blocks[0]?.props
    },
  }
}
const pick = async (label: string | RegExp, value: string) => {
  const control = await panel().findByLabelText(label)
  fireEvent.change(control, { target: { value } })
  // A number is applied when its field is left.
  if ((control as HTMLInputElement).type === 'number') fireEvent.blur(control)
}

beforeEach(() => {
  localStorage.setItem('deskdb_locale', 'en')
  window.scrollTo = () => {}
})

/** For each kind of block one change in its form, and what it writes. */
const changes: Record<string, { change: () => unknown; gives: object }> = {
  heading: { change: () => pick('Text', 'Shop'), gives: { text: 'Shop' } },
  text: { change: () => pick('Text', '**Hi**'), gives: { markdown: '**Hi**' } },
  divider: { change: () => pick('Width', '6'), gives: {} },
  links: {
    change: async () => {
      fireEvent.click(panel().getByText('Orders', { selector: 'summary *' }))
      await pick('Opens', 'url')
      await pick('Web address', 'https://example.org')
    },
    gives: { items: [{ url: 'https://example.org' }] },
  },
  filter: { change: () => pick('Label', 'Whose'), gives: { label: 'Whose', variable: 'who' } },
  list: {
    change: () => pick('A click sets', 'order'),
    gives: {
      tableId: 'orders',
      title: 'Orders',
      select: 'order',
      fieldIds: ['orders-name', 'state', 'due', 'amount', 'order-product'],
    },
  },
  board: { change: () => pick('Title', ''), gives: { groupFieldId: 'state' } },
  gallery: {
    change: () => pick('Pictures', 'contain'),
    gives: { imageFieldId: 'photo', fit: 'contain' },
  },
  record: { change: () => pick('Columns', '1'), gives: { record: 'order', columns: 1 } },
  view: {
    change: () => pick('Records at once', '20'),
    gives: { viewId: 'orders-view', pageSize: 20 },
  },
  form: { change: () => pick('After adding', 'set_variable'), gives: { after: 'set_variable' } },
  button: {
    change: async () => {
      await pick('Kind', 'set_variable')
      await pick('Variable', 'who')
    },
    gives: { action: { type: 'set_variable', variable: 'who' } },
  },
  metric: {
    change: async () => {
      await pick('Calculation', 'sum')
      await waitFor(() => panel().getByRole('option', { name: 'Amount' }))
      await pick('Field', 'amount')
    },
    gives: { aggregate: { fn: 'sum', fieldId: 'amount' } },
  },
  chart: { change: () => pick('Kind', 'line'), gives: { type: 'line', groupBy: 'due' } },
  totals: {
    change: () => pick('Amounts are per', '100'),
    gives: {
      tableId: 'products',
      record: 'product',
      linesTableId: 'lines',
      recordLink: 'line-product',
      weightField: 'quantity',
      itemsLink: 'line-part',
      itemsTableId: 'parts',
      per: 100,
    },
  },
}

describe('the forms made from the schemas', () => {
  it('covers every kind of block', () => {
    expect(Object.keys(changes).sort()).toEqual(catalogue.map((info) => info.name).sort())
    // Each has words of its own, and so has each of its properties.
    for (const { name, schema } of catalogue) {
      expect(Object.keys(en.editorBlocks)).toContain(name)
      const walk = (part: PropSchema, hint: string) => {
        for (const [prop, own] of Object.entries(part.properties ?? {})) {
          if (['args', 'operator', 'direction'].includes(prop)) continue
          expect(Object.keys(en.editorProps), `${hint}.${prop}`).toContain(prop)
          for (const option of own.enum ?? []) {
            expect(Object.keys(en.editorOptions), `${hint}.${prop}`).toContain(option)
          }
          walk(own.items ?? own, `${hint}.${prop}`)
        }
      }
      walk(schema as PropSchema, name)
    }
  })

  for (const { name, schema } of catalogue) {
    it(`${name}: shows its properties and writes a change`, async () => {
      const first = fresh(name)
      const { saved } = await open(first)
      const properties = (schema as PropSchema).properties ?? {}
      const field = (id: unknown) =>
        all.flatMap((table) => table.fields ?? []).find((one) => one.id === id)
      for (const prop of Object.keys(properties)) {
        const visible = visibleWhen[`${name}.${prop}`]
        if (visible && !visible({ root: first.props, owner: first.props, field })) continue
        // Of alternatives only the chosen one is there.
        if (alternatives[name]?.includes(prop) && first.props[prop] === undefined) continue
        const label = labelOf(en, `${name}.${prop}`)
        await waitFor(() => expect(panel().getAllByText(label).length, label).toBeGreaterThan(0))
      }
      const { change, gives } = changes[name] ?? { change: () => {}, gives: {} }
      await change()
      expect(await saved()).toMatchObject(gives)
    })
  }

  it('starts over what was about a table when another one is chosen', async () => {
    const { saved } = await open(fresh('list'))
    await pick('Table', 'parts')
    await waitFor(() => panel().getByRole('option', { name: 'Parts' }))
    await waitFor(() =>
      expect(panel().getByLabelText<HTMLInputElement>('Title').value).toBe('Parts'),
    )
    expect(await saved()).toEqual({
      tableId: 'parts',
      title: 'Parts',
      fieldIds: ['parts-name', 'weight', 'cost'],
    })
  })

  it('creates the variable that a property needs', async () => {
    const server = startServer([fresh('list')])
    await openEditor()
    fireEvent.click(await screen.findByRole('button', { name: /^Move/ }))
    await pick('A click sets', '+')
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(server.page.version).toBe(2))
    const { variables: made, blocks } = server.page.document
    expect(made).toEqual([{ name: 'orders', type: 'record', tableId: 'orders' }])
    expect(blocks[0]?.props.select).toBe('orders')
  })

  it('offers a filter for a record that nothing chooses', async () => {
    const { server, saved } = await open(fresh('record'))
    fireEvent.click(await panel().findByRole('button', { name: 'Add a filter to choose it' }))
    await saved()
    expect(server.page.document.blocks).toMatchObject([
      { id: 'b1', type: 'record', y: 1 },
      { id: 'b2', type: 'filter', y: 0, props: { variable: 'order' } },
    ])
    expect(panel().queryByText('No block sets this variable yet.')).toBeNull()
  })

  it('filters by a variable of the page', async () => {
    const { saved } = await open(fresh('list'))
    fireEvent.click(await panel().findByRole('button', { name: 'Add condition' }))
    await pick('Field name', 'order-product')
    await pick('Where the value comes from', 'product')
    expect((await saved())?.filter).toMatchObject({
      args: [{ fieldId: 'order-product', value: { var: 'product' } }],
    })
  })

  it('orders and removes fields', async () => {
    const { saved } = await open(fresh('list'))
    fireEvent.click(await panel().findByRole('button', { name: 'Move Due up' }))
    fireEvent.click(panel().getByRole('button', { name: 'Remove Amount' }))
    expect((await saved())?.fieldIds).toEqual(['orders-name', 'due', 'state', 'order-product'])
  })
})
