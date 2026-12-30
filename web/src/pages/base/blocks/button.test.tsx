// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as api from '../../../lib/api/generated'
import { I18nProvider } from '../../../lib/i18n'
import ButtonBlock from './button'
import type { BlockProps } from './schema.gen'
import type { VariableValues } from './types'

vi.mock('@tanstack/react-router', () => ({ useNavigate: () => vi.fn() }))
vi.mock('../../../lib/api/generated', () => ({
  createRecords: vi.fn(),
  updateRecords: vi.fn(),
  pressButton: vi.fn(),
  getButtonPress: vi.fn(),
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
) {
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nProvider>
        <ButtonBlock
          block={{ id: 'b1', type: 'button', x: 0, y: 0, w: 2, h: 1, props: {} }}
          props={props}
          result={{ ok: true, values: props.action?.values?.length ?? 0, ...data }}
          variables={variables}
          setVariable={setVariable}
          refresh={refresh}
          canEdit={canEdit}
        />
      </I18nProvider>
    </QueryClientProvider>,
  )
}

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
    await waitFor(() => expect(setVariable).toHaveBeenCalledWith('status', 'x'))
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
