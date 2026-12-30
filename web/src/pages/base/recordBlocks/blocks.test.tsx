// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { ToastProvider } from '../../../components/Toast'
import type { Field } from '../../../lib/api/queries'
import { I18nProvider } from '../../../lib/i18n'
import { en } from '../../../locales/pages/en'
import BoardBlock from './BoardBlock'
import { emptyText } from './emptyText'
import RecordBlock from './RecordBlock'

const role = vi.hoisted(() => ({ capabilities: ['records.write'] }))

vi.mock('../../../lib/realtime-context', () => ({
  useTableRealtime: () => [],
  useLinkedTablesRealtime: () => {},
}))
vi.mock('../../../lib/api/queries', async (importOriginal) => {
  const query = (data: unknown) => () => ({ data, isPending: false, error: null })
  const field = (id: string, name: string, type: string, more: Partial<Field> = {}) => ({
    id,
    name,
    type,
    description: '',
    options: {},
    isPrimary: false,
    readOnly: false,
    required: false,
    unique: false,
    ...more,
  })
  return {
    ...(await importOriginal<typeof import('../../../lib/api/queries')>()),
    useBase: () => ({
      data: { id: 'b1', workspaceId: 'w1', role: 'editor', capabilities: role.capabilities },
    }),
    useSession: () => ({ session: { workspaces: [] }, loading: false }),
    useWorkspaceMembers: query([]),
    useTable: query({
      id: 't1',
      name: 'Tasks',
      views: [],
      fields: [
        field('name', 'Name', 'text', { isPrimary: true }),
        field('status', 'Status', 'singleSelect', {
          options: { options: [{ id: 'done', name: 'Done' }] },
        }),
        field('notes', 'Notes', 'longText'),
        field('owner', 'Owner', 'text'),
      ],
    }),
  }
})

function show(block: ReactNode) {
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nProvider>
        <ToastProvider>{block}</ToastProvider>
      </I18nProvider>
    </QueryClientProvider>,
  )
}

const common = {
  block: { id: 'b1', type: 'x', x: 0, y: 0, w: 12, h: 4, props: {} },
  variables: { status: 'done' },
  setVariable: () => {},
  refresh: () => {},
  canEdit: false,
}

const record = (values: Record<string, unknown>) => ({
  id: 'r1',
  values,
  createdAt: '',
  updatedAt: '',
})

const answer = (records: unknown[]) => ({
  ok: true,
  tableId: 't1',
  fieldIds: ['name', 'status', 'notes', 'owner'],
  records,
})

describe('the board block', () => {
  const props = { tableId: 't1', groupFieldId: 'status', editable: true }
  const board = (more: object = {}) =>
    show(
      <BoardBlock
        {...common}
        props={{ ...props, ...more }}
        result={answer([record({ name: 'Write', status: 'done' })])}
      />,
    )

  it('lets somebody who may write move cards', () => {
    role.capabilities = ['records.write']
    board()
    expect(screen.getByRole('article').getAttribute('draggable')).toBe('true')
    expect(screen.queryByRole('button', { name: /add/i })).toBeNull()
  })

  it('refuses that without write access, and when it is not editable', () => {
    role.capabilities = []
    const { unmount } = board()
    expect(screen.getByRole('article').getAttribute('draggable')).toBe('false')
    unmount()
    role.capabilities = ['records.write']
    board({ editable: false })
    expect(screen.getByRole('article').getAttribute('draggable')).toBe('false')
  })

  it('says that some filters do not apply, and to editors what is missing', () => {
    const result = {
      ...answer([record({ name: 'Write', status: 'done' })]),
      filterIncomplete: true,
    }
    const { unmount } = show(<BoardBlock {...common} props={props} result={result} />)
    expect(screen.getByRole('note').textContent).toBe(en.pageFilterIncomplete)
    unmount()
    const told = { ...result, dropped: [{ fieldId: 'gone', part: 'filter' as const }] }
    show(<BoardBlock {...common} props={props} result={told} />)
    expect(screen.getByRole('note').textContent).toBe(en.pageFieldsMissing)
  })

  it('names the variables when nothing matches', () => {
    const filter = { operator: 'eq', fieldId: 'status', value: { var: 'status' } }
    show(<BoardBlock {...common} props={{ ...props, filter }} result={answer([])} />)
    expect(screen.getByText('No Tasks with Status = Done.')).toBeTruthy()
  })
})

describe('the record block', () => {
  const props = { tableId: 't1', record: 'pick', fieldIds: ['owner', 'notes', 'status'] }
  const one = answer([record({ name: 'Write', notes: 'first\nsecond' })])

  it('shows the fields in the chosen order, without the empty ones when asked', () => {
    const { container, unmount } = show(<RecordBlock {...common} props={props} result={one} />)
    expect(screen.getByRole('heading', { name: 'Write' })).toBeTruthy()
    const names = () => [...container.querySelectorAll('dt')].map((node) => node.textContent)
    expect(names()).toEqual(['Owner', 'Notes', 'Status'])
    unmount()
    const hidden = show(
      <RecordBlock {...common} props={{ ...props, hideEmpty: true }} result={one} />,
    )
    expect([...hidden.container.querySelectorAll('dt')].map((n) => n.textContent)).toEqual([
      'Notes',
    ])
    expect(within(hidden.container).getByText(/first/).className).toContain('whitespace-pre-wrap')
  })

  it('has inputs only for somebody who may write', () => {
    role.capabilities = []
    const { unmount } = show(
      <RecordBlock {...common} props={{ ...props, editable: true }} result={one} />,
    )
    expect(screen.queryByRole('textbox')).toBeNull()
    unmount()
    role.capabilities = ['records.write']
    show(<RecordBlock {...common} props={{ ...props, editable: true }} result={one} />)
    expect(screen.getByLabelText('Owner').tagName).toBe('INPUT')
  })

  it('says so while no record is chosen', () => {
    show(<RecordBlock {...common} props={props} result={answer([])} />)
    expect(screen.getByText(en.pageNoRecordChosen)).toBeTruthy()
  })
})

describe('filters with variables', () => {
  it('says what there is none of', () => {
    const filter = { operator: 'eq', fieldId: 'due', value: { var: 'span' } }
    expect(emptyText(en, 'Tasks', undefined, {}, [], [])).toBe(en.pageNoRecords)
    expect(emptyText(en, 'Tasks', filter, {}, [], [])).toBe('No Tasks match.')
  })
})

describe('a record block with one field', () => {
  const block = (fieldIds: string[], editable = false) =>
    show(
      <RecordBlock
        {...common}
        props={{ tableId: 't1', record: 'task', fieldIds, editable }}
        result={answer([record({ name: 'Write', notes: 'Long words', owner: 'Ada' })])}
      />,
    )

  it('does not show the label of one long text', () => {
    block(['notes'])
    expect(screen.getByRole('heading', { name: 'Write' })).toBeTruthy()
    expect(screen.getByText('Notes').className).toBe('sr-only')
  })

  it('keeps the label of one short value, and of two fields', () => {
    block(['owner'])
    expect(screen.getByText('Owner').className).not.toBe('sr-only')
  })

  it('shows no heading above the name alone', () => {
    block(['name'], true)
    expect(screen.queryByRole('heading', { name: 'Write' })).toBeNull()
  })
})
