// The base that the tests of the page editor work in, and the parts of the app
// around the editor that they leave out. It imports nothing of the app, because
// module mocks read it.
import type { ReactNode } from 'react'
import { vi } from 'vitest'

const field = (id: string, name: string, type: string, more: object = {}) => ({
  id,
  name,
  type,
  options: {},
  sortable: true,
  filterOperators: type === 'link' ? ['linksTo'] : ['eq', 'isEmpty'],
  readOnly: false,
  required: false,
  isPrimary: false,
  ...more,
})
const link = (id: string, name: string, targetTableId: string) =>
  field(id, name, 'link', { options: { targetTableId }, sortable: false })
const table = (id: string, name: string, fields: object[]) => ({
  id,
  name,
  baseId: 'b1',
  fields: [field(`${id}-name`, 'Name', 'text', { isPrimary: true }), ...fields],
  views: [{ id: `${id}-view`, name: `All ${name}`, type: 'grid', personal: false, config: {} }],
})

export const tables = [
  table('orders', 'Orders', [
    field('state', 'State', 'singleSelect', {
      options: {
        choices: [
          { id: 'open', name: 'Open', color: '#2563eb' },
          { id: 'done', name: 'Done', color: '#16a34a' },
        ],
      },
    }),
    field('due', 'Due', 'date'),
    field('amount', 'Amount', 'number'),
    field('photo', 'Photo', 'attachment'),
    link('order-product', 'Product', 'products'),
  ]),
  table('products', 'Products', [field('pieces', 'Pieces', 'number')]),
  table('lines', 'Lines', [
    link('line-product', 'Product', 'products'),
    link('line-part', 'Part', 'parts'),
    field('quantity', 'Quantity', 'number'),
  ]),
  table('parts', 'Parts', [field('weight', 'Weight', 'number'), field('cost', 'Cost', 'number')]),
]

/** Parts of the app around the editor that its tests leave out. */
export const AppShell = ({ children }: { children: ReactNode }) => <main>{children}</main>

export const queries = () => {
  const query = (data: unknown) => () => ({ data, isLoading: false })
  return {
    useSetupStatus: query({ needsSetup: false }),
    useSession: () => ({
      loading: false,
      session: {
        user: { id: 'u1', email: 'ada@example.org' },
        security: {},
        workspaces: [{ id: 'w1', timeZone: 'UTC', role: 'editor', capabilities: [] }],
      },
    }),
    useBase: query({ id: 'b1', name: 'Base', workspaceId: 'w1' }),
    useBases: query([]),
    useTables: query(tables.map(({ id, name }) => ({ id, name, fieldCount: 5 }))),
    useWorkspaceMembers: query([{ id: 'u1', name: 'Ada', email: 'ada@example.org' }]),
    useCreateTable: () => ({ mutateAsync: vi.fn(), isPending: false }),
    useManageTables: () => ({ mutateAsync: vi.fn(), isPending: false }),
    useBaseOverview: query({ tables: [] }),
  }
}

export const realtime = {
  RealtimeProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
  useBaseRealtime: () => {},
  useWorkspaceRealtime: () => {},
  useRealtimeClient: () => null,
}
