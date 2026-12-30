// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../lib/i18n'
import { BlockPageContext } from './blocks/context'
import FilterBlock from './blocks/filter'
import FormBlock from './blocks/form'
import { presetOf, presetRange } from './dateRanges'
import { resolvePeople } from './pageVariables'

const field = (id: string, name: string, type: string, extra = {}) => ({
  id,
  name,
  type,
  description: '',
  options: {},
  readOnly: false,
  required: false,
  isPrimary: false,
  ...extra,
})
const log = {
  id: 'log',
  name: 'Log',
  storage: {},
  fields: [
    field('entry', 'Entry', 'text', { isPrimary: true }),
    field('note', 'Note', 'text', { readOnly: true }),
    field('task', 'Task', 'link', { link: { targetTableId: 'tasks' } }),
  ],
}
const tasks = {
  id: 'tasks',
  name: 'Tasks',
  fields: [field('title', 'Title', 'text', { isPrimary: true })],
}
const created = vi.fn(async (_body: unknown) => [{ id: 'new', values: {} }])

vi.mock('../../lib/api/queries', async (importOriginal) => {
  const real = await importOriginal<typeof import('../../lib/api/queries')>()
  return {
    ...real,
    useBase: () => ({ data: { id: 'b1', workspaceId: 'w1' } }),
    useTable: (id: string) => ({ data: id === 'log' ? log : tasks, isLoading: false }),
    tableOptions: (id: string) => ({ queryKey: ['t', id], queryFn: async () => tasks }),
    useRecord: () => ({ data: { id: 'r1', values: { title: 'Call Ada' } }, isError: false }),
    useWorkspaceMembers: () => ({ data: [{ id: 'u2', name: 'Bob', email: '' }] }),
    useCreateRecords: () => ({ mutateAsync: created, isPending: false }),
  }
})
vi.mock('../../lib/permissions', () => ({ usePermissionsIn: () => ({ can: () => true }) }))

afterEach(cleanup)

const declared = [
  { name: 'who', type: 'person' as const },
  { name: 'task', type: 'record' as const, tableId: 'tasks' },
  { name: 'q', type: 'text' as const },
]

function show(node: (set: (name: string, value: unknown) => void) => ReactNode, chosen = {}) {
  const set = vi.fn()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nProvider>
        <BlockPageContext.Provider
          value={{ baseId: 'b1', pageId: 'p1', headingOffset: 0, declared, chosen }}
        >
          {node(set)}
        </BlockPageContext.Provider>
      </I18nProvider>
    </QueryClientProvider>,
  )
  return set
}

const common = {
  block: { id: 'b1', type: 'form', x: 0, y: 0, w: 4, h: 4, props: {} },
  result: undefined,
  refresh: () => {},
  canEdit: false,
}

describe('form block', () => {
  const props = {
    tableId: 'log',
    fields: [
      { fieldId: 'entry', required: true },
      { fieldId: 'note' },
      { fieldId: 'task', default: { var: 'task' } },
    ],
    after: 'set_variable' as const,
    variable: 'last',
  }

  it('asks for what it requires, and creates a record linked to the variable', async () => {
    const set = show((setVariable) => (
      <FormBlock {...common} props={props} variables={{ task: 'r1' }} setVariable={setVariable} />
    ))
    expect(await screen.findByText('Call Ada')).toBeTruthy()
    // What the viewer may not write is not asked for.
    expect(screen.queryByLabelText(/Note/)).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'Add record' }))
    expect(await screen.findByRole('alert')).toBeTruthy()
    expect(created).not.toHaveBeenCalled()

    fireEvent.change(screen.getByLabelText(/Entry/), { target: { value: 'done' } })
    fireEvent.click(screen.getByRole('button', { name: 'Add record' }))
    await waitFor(() => expect(set).toHaveBeenCalledWith('last', 'new'))
    expect(created).toHaveBeenCalledWith({ records: [{ values: { entry: 'done', task: ['r1'] } }] })
    expect((screen.getByLabelText(/Entry/) as HTMLInputElement).value).toBe('')
  })
})

describe('a required link field', () => {
  const props = { tableId: 'log', fields: [{ fieldId: 'task', required: true }] }

  it('says that it is required, and takes the focus when it is missing', async () => {
    show(() => <FormBlock {...common} props={props} variables={{}} setVariable={() => {}} />)
    const group = await screen.findByRole('group', { name: /Task.*\(Required\)/ })
    fireEvent.click(screen.getByRole('button', { name: 'Add record' }))
    expect(group.getAttribute('aria-invalid')).toBe('true')
    const message = document.getElementById(group.getAttribute('aria-describedby') ?? '')
    expect(message?.textContent).toBeTruthy()
    expect(document.activeElement).toBe(screen.getByRole('combobox'))
  })
})

describe('a form with a value of its own that the viewer lost', () => {
  // The server counts two such fields in the stored form; the viewer's form has one.
  const narrowed = {
    tableId: 'log',
    fields: [{ fieldId: 'entry' }, { fieldId: 'task', default: { var: 'task' } }],
  }
  const block = (defaults: number) => (
    <FormBlock
      {...common}
      result={{ ok: true, defaults }}
      props={narrowed}
      variables={{ task: 'r1' }}
      setVariable={() => {}}
    />
  )

  it('cannot be sent, and says so', async () => {
    show(() => block(2))
    expect(await screen.findByText(/You cannot use this form/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Add record' })).toBeNull()
  })

  it('works when every such field is there', async () => {
    show(() => block(1))
    expect(await screen.findByRole('button', { name: 'Add record' })).toBeTruthy()
  })
})

describe('filter block', () => {
  it('offers Any, Me and the members', () => {
    const set = show((setVariable) => (
      <FilterBlock
        {...common}
        props={{ variable: 'who' }}
        variables={{}}
        setVariable={setVariable}
      />
    ))
    const select = screen.getByLabelText('Person')
    expect([...select.querySelectorAll('option')].map((o) => o.textContent)).toEqual([
      'Any',
      'Me',
      'Bob',
    ])
    fireEvent.change(select, { target: { value: 'me' } })
    expect(set).toHaveBeenCalledWith('who', 'me')
  })

  it('writes a search text after a pause', async () => {
    const set = show((setVariable) => (
      <FilterBlock {...common} props={{ variable: 'q' }} variables={{}} setVariable={setVariable} />
    ))
    fireEvent.change(screen.getByLabelText('Search'), { target: { value: 'ab' } })
    expect(set).not.toHaveBeenCalled()
    await waitFor(() => expect(set).toHaveBeenCalledWith('q', 'ab'))
  })

  it('makes the first value of a typing run a step of the history, not the next ones', async () => {
    const set = show((setVariable) => (
      <FilterBlock {...common} props={{ variable: 'q' }} variables={{}} setVariable={setVariable} />
    ))
    const input = screen.getByLabelText('Search')
    fireEvent.focus(input)
    fireEvent.change(input, { target: { value: 'a' } })
    await waitFor(() => expect(set).toHaveBeenLastCalledWith('q', 'a'))
    fireEvent.change(input, { target: { value: 'ab' } })
    await waitFor(() => expect(set).toHaveBeenLastCalledWith('q', 'ab', false, true))
    fireEvent.focus(input)
    fireEvent.change(input, { target: { value: 'abc' } })
    await waitFor(() => expect(set).toHaveBeenLastCalledWith('q', 'abc'))
  })

  it('shows the chosen record by name, and takes it away', async () => {
    const set = show(
      (setVariable) => (
        <FilterBlock
          {...common}
          props={{ variable: 'task' }}
          variables={{}}
          setVariable={setVariable}
        />
      ),
      { task: 'r1' },
    )
    fireEvent.click(await screen.findByRole('button', { name: 'Remove Call Ada' }))
    expect(set).toHaveBeenCalledWith('task', undefined)
    expect(document.activeElement).toBe(screen.getByRole('combobox'))
  })
})

describe('values', () => {
  it('resolves me per viewer', () => {
    const declared = [{ name: 'who', type: 'person' as const }]
    expect(resolvePeople(declared, { who: 'me' }, 'u1')).toEqual({ who: 'u1' })
    expect(resolvePeople(declared, { who: 'u2' }, 'u1')).toEqual({ who: 'u2' })
  })

  it('counts date ranges from today', () => {
    expect(presetRange('week', '2026-03-03')).toEqual({ from: '2026-02-25', to: '2026-03-03' })
    expect(presetRange('lastMonth', '2026-01-15')).toEqual({ from: '2025-12-01', to: '2025-12-31' })
    expect(presetRange('thisMonth', '2028-02-10')).toEqual({ from: '2028-02-01', to: '2028-02-29' })
    expect(presetOf({ from: '2026-01-01', to: '2026-12-31' }, '2026-05-05')).toBe('year')
    expect(presetOf({ from: '2026-01-02' }, '2026-05-05')).toBeUndefined()
  })
})
