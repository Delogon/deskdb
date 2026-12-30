// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as api from '../../../lib/api/generated'
import { I18nProvider } from '../../../lib/i18n'
import ButtonBlock from './button'
import { type BlockPage, BlockPageContext } from './context'
import type { BlockProps } from './schema.gen'
import type { VariableValues } from './types'

vi.mock('@tanstack/react-router', () => ({ useNavigate: () => vi.fn() }))
vi.mock('../../../lib/api/generated', () => ({
  createRecords: vi.fn(),
  updateRecords: vi.fn(),
  pressButton: vi.fn(),
  getButtonPress: vi.fn(),
  getTable: vi.fn(),
  getRecord: vi.fn(),
}))

const answer = (data: unknown) =>
  Promise.resolve({ data, response: new Response(null, { status: 200 }) }) as never

const setVariable = vi.fn()
const refresh = vi.fn()

function show(
  props: BlockProps['button'],
  data: Record<string, unknown> = {},
  variables: VariableValues = {},
  canEdit = false,
  page: Partial<BlockPage> = {},
) {
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nProvider>
        <BlockPageContext.Provider
          value={{ baseId: '', pageId: 'p1', headingOffset: 0, declared, chosen: {}, ...page }}
        >
          <ButtonBlock
            block={{ id: 'b1', type: 'button', x: 0, y: 0, w: 2, h: 1, props: {} }}
            props={props}
            result={{ ok: true, values: props.action?.values?.length ?? 0, ...data }}
            variables={variables}
            setVariable={setVariable}
            refresh={refresh}
            canEdit={canEdit}
          />
        </BlockPageContext.Provider>
      </I18nProvider>
    </QueryClientProvider>,
  )
}

const declared = [{ name: 'task', type: 'record' as const, tableId: 't1' }]

const button = (name = 'Go') => screen.getByRole('button', { name })
const status = () => screen.getByRole('status').textContent

const update: BlockProps['button'] = {
  label: 'Go',
  tableId: 't1',
  record: 'task',
  action: {
    type: 'update_record',
    values: [
      { fieldId: 'f1', value: 'done' },
      { fieldId: 'f2', value: { var: 'me' } },
      { fieldId: 'f3', value: { var: 'tag' } },
    ],
  },
}

describe('button block', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(api.createRecords).mockImplementation(() => answer([]))
    vi.mocked(api.updateRecords).mockImplementation(() => answer([]))
  })
  afterEach(() => vi.restoreAllMocks())

  it('updates the selected record with fixed values and variables', async () => {
    show(update, { lists: ['f3'] }, { task: 'r1', me: 'u1', tag: 'optA' })
    fireEvent.click(button())
    await waitFor(() => expect(status()).toBe('Done.'))
    expect(api.updateRecords).toHaveBeenCalledWith({
      path: { tableId: 't1' },
      body: { records: [{ id: 'r1', values: { f1: 'done', f2: 'u1', f3: ['optA'] } }] },
    })
    expect(refresh).toHaveBeenCalled()
  })

  it('creates a record, and says what failed', async () => {
    vi.mocked(api.createRecords).mockImplementation(
      () =>
        Promise.resolve({
          error: { status: 422, detail: 'Name is required.' },
          response: new Response(null, { status: 422 }),
        }) as never,
    )
    show({ label: 'Go', tableId: 't1', action: { type: 'create_record' } })
    fireEvent.click(button())
    await waitFor(() => expect(status()).toContain('Failed: Name is required.'))
  })

  it.each([
    ['no record is selected', {}, { me: 'u1', tag: 'x' }, 'Select a record first.'],
    ['a variable is unset', {}, { task: 'r1', me: 'u1' }, 'Choose a value for “tag” first.'],
    ['the viewer may not write', { blocked: 'no_write' }, {}, 'You may not change these records.'],
    ['a value was narrowed away', { values: 4 }, {}, 'not available to you'],
    ['an automation is off', { blocked: 'automation_off' }, {}, 'turned off'],
  ])('is disabled when %s', (_, data, variables, why) => {
    show(update, data, variables)
    expect(button().getAttribute('aria-disabled')).toBe('true')
    expect(button().title).toContain(why)
    fireEvent.click(button())
    expect(status()).toContain(why)
    expect(api.updateRecords).not.toHaveBeenCalled()
  })

  it('is disabled when the action was narrowed away', () => {
    show({ label: 'Go' } as BlockProps['button'])
    expect(button().getAttribute('aria-disabled')).toBe('true')
  })

  it('asks before a danger button acts, also without a question of its own', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
    show({
      label: 'Go',
      style: 'danger',
      action: { type: 'set_variable', variable: 'status', value: 'x' },
    })
    fireEvent.click(button())
    expect(confirm).toHaveBeenCalledWith('“Go”: do you really want to do this?')
    expect(setVariable).not.toHaveBeenCalled()
    confirm.mockReturnValue(true)
    fireEvent.click(button())
    await waitFor(() => expect(setVariable).toHaveBeenCalledWith('status', 'x', false))
  })

  it('runs an automation and follows its run', async () => {
    vi.mocked(api.pressButton).mockImplementation(() => answer({ runId: 'run', status: 'queued' }))
    vi.mocked(api.getButtonPress).mockImplementation(() =>
      answer({ runId: 'run', status: 'failed', message: 'The automation failed.' }),
    )
    show(
      { label: 'Go', action: { type: 'run_automation', automationId: 'a1' } },
      { automation: { name: 'Finish', owner: 'Ada' } },
      {},
      true,
    )
    expect(screen.getByText('Runs the automation “Finish” of Ada.')).toBeTruthy()
    fireEvent.click(button())
    await waitFor(() => expect(status()).toBe('Queued…'))
    await waitFor(() => expect(status()).toBe('Failed: The automation failed.'), { timeout: 3000 })
  })
})

describe('a button on a page that an address filled in', () => {
  const field = (id: string, name: string, type: string, more: object = {}) => ({
    id,
    name,
    type,
    options: {},
    ...more,
  })
  const table = {
    id: 't1',
    fields: [
      field('name', 'Name', 'text', { isPrimary: true }),
      field('f1', 'Status', 'text'),
      field('f2', 'Count', 'number'),
    ],
  }
  const props: BlockProps['button'] = {
    label: 'Go',
    tableId: 't1',
    record: 'task',
    action: {
      type: 'update_record',
      values: [
        { fieldId: 'f1', value: 'done' },
        { fieldId: 'f2', value: { var: 'amount' } },
      ],
    },
  }
  const variables = { task: 'r1', amount: 5 }

  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(api.updateRecords).mockImplementation(() => answer([]))
    vi.mocked(api.getTable).mockImplementation(() => answer(table))
    vi.mocked(api.getRecord).mockImplementation(() =>
      answer({ id: 'r1', values: { name: 'Pay the invoice' } }),
    )
  })
  afterEach(() => vi.restoreAllMocks())

  it.each([['task'], ['amount']])(
    'asks and names the record and the values when %s came from it',
    async (name) => {
      const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
      show(props, {}, variables, false, { unpicked: new Set([name]) })
      fireEvent.click(button())
      await waitFor(() => expect(confirm).toHaveBeenCalled())
      expect(confirm.mock.calls[0]?.[0]).toBe(
        '“Go”: do you really want to do this?\n\nRecord: Pay the invoice\nStatus: done\nCount: 5\nThe address of this page chose some of this, not you.',
      )
      expect(api.updateRecords).not.toHaveBeenCalled()
      confirm.mockReturnValue(true)
      fireEvent.click(button())
      await waitFor(() => expect(status()).toBe('Done.'))
    },
  )

  it('does not ask when the person picked them', async () => {
    const confirm = vi.spyOn(window, 'confirm')
    show(props, {}, variables, false, { unpicked: new Set() })
    fireEvent.click(button())
    await waitFor(() => expect(status()).toBe('Done.'))
    expect(confirm).not.toHaveBeenCalled()
  })

  it('names the record also in a question of its own', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
    show({ ...props, confirm: 'Sure?' }, {}, variables)
    fireEvent.click(button())
    await waitFor(() => expect(confirm).toHaveBeenCalled())
    expect(confirm.mock.calls[0]?.[0]).toBe(
      'Sure?\n\nRecord: Pay the invoice\nStatus: done\nCount: 5',
    )
  })

  it.each([['task'], ['amount']])('refuses when the server did not use %s', (name) => {
    show(props, {}, variables, false, { ignored: [name] })
    expect(button().getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(button())
    expect(status()).toBe(`The value of “${name}” cannot be used. Choose another one.`)
    expect(api.updateRecords).not.toHaveBeenCalled()
  })

  it('copies a value without counting it as picked', async () => {
    show(
      {
        label: 'Go',
        action: { type: 'set_variable', variable: 'other', value: { var: 'amount' } },
      },
      {},
      variables,
      false,
      { unpicked: new Set(['amount']) },
    )
    fireEvent.click(button())
    await waitFor(() => expect(setVariable).toHaveBeenCalledWith('other', 5, true))
  })
})
