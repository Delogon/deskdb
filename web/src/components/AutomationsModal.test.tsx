import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  type Automation,
  useAutomationRuns,
  useAutomations,
  useBaseFields,
  useCreateAutomation,
  useManageAutomation,
  useSampleRecords,
} from '../lib/api/automations'
import type { TableOverview } from '../lib/api/generated'
import { useWorkspaceMembers } from '../lib/api/queries'
import { I18nProvider } from '../lib/i18n'
import { loadMessages } from '../locales'
import { AutomationsModal } from './AutomationsModal'

vi.mock('../lib/api/queries', () => ({ useWorkspaceMembers: vi.fn() }))
vi.mock('../lib/api/automations', async (original) => {
  const real = await original<typeof import('../lib/api/automations')>()
  return {
    ACTION_TYPES: real.ACTION_TYPES,
    TRIGGER_TYPES: real.TRIGGER_TYPES,
    useAutomations: vi.fn(),
    useCreateAutomation: vi.fn(),
    useManageAutomation: vi.fn(),
    useAutomationRuns: vi.fn(),
    useBaseFields: vi.fn(),
    useSampleRecords: vi.fn(),
  }
})

const tables = [
  { id: 't-tasks', name: 'Tasks', views: [] },
  { id: 't-log', name: 'Log', views: [] },
] as unknown as TableOverview[]

const fields = {
  't-tasks': [
    {
      id: 'f-title',
      name: 'Title',
      type: 'text',
      isPrimary: true,
      readOnly: false,
      filterOperators: ['eq'],
    },
  ],
  't-log': [{ id: 'f-entry', name: 'Entry', type: 'text', isPrimary: true, readOnly: false }],
}

const existing: Automation = {
  id: 'a-1',
  baseId: 'b-1',
  name: 'Log tasks',
  enabled: false,
  trigger: { type: 'record.created', tableId: 't-tasks' },
  actions: [
    {
      type: 'record.create',
      tableId: 't-log',
      values: { 'f-entry': { ref: 'trigger.record.id' } },
    },
    { type: 'user.notify', to: [{ value: 'u-1' }], body: { template: 'Hi' } },
  ],
  loopLimit: 0,
  createdAt: '2026-12-01T10:00:00Z',
  updatedAt: '2026-12-01T10:00:00Z',
}

const create = vi.fn()
const update = vi.fn()
const test = vi.fn()

function mutation(fn: ReturnType<typeof vi.fn>) {
  return { mutate: vi.fn(), mutateAsync: fn, isPending: false, error: null, reset: vi.fn() }
}

function renderModal(focusId?: string) {
  render(
    <I18nProvider>
      <AutomationsModal
        open
        onClose={() => {}}
        baseId="b-1"
        workspaceId="w-1"
        tables={tables}
        focusId={focusId}
      />
    </I18nProvider>,
  )
}

describe('AutomationsModal', () => {
  beforeAll(() => {
    if (typeof HTMLDialogElement !== 'undefined' && !HTMLDialogElement.prototype.showModal) {
      HTMLDialogElement.prototype.showModal = function showModal() {
        this.setAttribute('open', '')
      }
      HTMLDialogElement.prototype.close = function close() {
        this.removeAttribute('open')
      }
    }
  })

  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    for (const fn of [create, update, test]) fn.mockReset()
    vi.mocked(useAutomations).mockReturnValue({ data: [existing] } as unknown as ReturnType<
      typeof useAutomations
    >)
    vi.mocked(useCreateAutomation).mockReturnValue(
      mutation(create) as unknown as ReturnType<typeof useCreateAutomation>,
    )
    vi.mocked(useManageAutomation).mockReturnValue({
      update: mutation(update),
      remove: mutation(vi.fn()),
      rotate: mutation(vi.fn()),
      test: mutation(test),
    } as unknown as ReturnType<typeof useManageAutomation>)
    vi.mocked(useBaseFields).mockReturnValue(fields as unknown as ReturnType<typeof useBaseFields>)
    vi.mocked(useSampleRecords).mockReturnValue({
      data: { records: [{ id: 'r-1', values: { 'f-title': 'Write docs' } }] },
    } as unknown as ReturnType<typeof useSampleRecords>)
    vi.mocked(useWorkspaceMembers).mockReturnValue({
      data: [{ id: 'u-1', name: 'Ada', email: 'ada@example.org', role: 'owner' }],
    } as unknown as ReturnType<typeof useWorkspaceMembers>)
    vi.mocked(useAutomationRuns).mockReturnValue({
      data: {
        runs: [
          {
            id: 'run-1',
            automationId: 'a-1',
            status: 'failed',
            test: true,
            depth: 0,
            trigger: { type: 'record.created' },
            createdAt: '2026-12-01T10:00:00Z',
            durationMs: 12,
            error: 'Step 1 (url.call) failed: The server answered 500.',
            steps: [
              {
                index: 0,
                type: 'url.call',
                status: 'failed',
                durationMs: 10,
                error: 'The server answered 500.',
                input: { url: 'https://example.com/' },
                output: { status: 500 },
              },
            ],
          },
        ],
      },
    } as unknown as ReturnType<typeof useAutomationRuns>)
  })

  it('builds a new automation with a step that refers to the trigger', async () => {
    create.mockResolvedValue({ ...existing, id: 'a-2', name: 'Copy titles' })
    renderModal()
    fireEvent.click(screen.getByRole('button', { name: 'New automation' }))
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Copy titles' } })
    fireEvent.change(screen.getByLabelText('Step type'), { target: { value: 'record.create' } })
    fireEvent.click(screen.getByRole('button', { name: 'Add step' }))
    const step = screen.getByRole('region', { name: 'Step 1: Create a record' })
    fireEvent.change(within(step).getByLabelText('Step 1: Table'), { target: { value: 't-log' } })
    fireEvent.change(within(step).getByLabelText('Step 1: Set a field'), {
      target: { value: 'f-entry' },
    })
    fireEvent.click(within(step).getByRole('button', { name: 'Set a field' }))
    fireEvent.change(within(step).getByLabelText('Insert a reference into Step 1: Entry'), {
      target: { value: 'trigger.record.values.f-title' },
    })
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Create automation' }))
    })
    expect(create).toHaveBeenCalledWith({
      name: 'Copy titles',
      enabled: false,
      trigger: { type: 'record.created', tableId: 't-tasks' },
      actions: [
        {
          type: 'record.create',
          tableId: 't-log',
          values: { 'f-entry': { template: '{{trigger.record.values.f-title}}' } },
        },
      ],
      loopLimit: 0,
      conditions: undefined,
    })
  })

  it('reorders steps with the keyboard-reachable buttons and saves the order', async () => {
    update.mockResolvedValue(existing)
    renderModal('a-1')
    expect(screen.getByRole('region', { name: 'Step 1: Create a record' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Move Step 2 up' }))
    expect(screen.getByRole('region', { name: 'Step 1: Notify members in the app' })).toBeTruthy()
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Save automation' }))
    })
    const body = update.mock.calls[0]?.[0].body
    expect(body.actions.map((a: { type: string }) => a.type)).toEqual([
      'user.notify',
      'record.create',
    ])
    expect(body.conditions).toEqual({ operator: 'and', args: [] })
  })

  it('runs a test with a sample record and shows its steps', async () => {
    test.mockResolvedValue({
      id: 'run-2',
      automationId: 'a-1',
      status: 'succeeded',
      test: true,
      depth: 0,
      trigger: {},
      createdAt: '2026-12-01T10:00:00Z',
      steps: [{ index: 0, type: 'record.create', status: 'succeeded', durationMs: 3 }],
    })
    renderModal('a-1')
    fireEvent.change(screen.getByLabelText('Sample record'), { target: { value: 'r-1' } })
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Run test' }))
    })
    expect(update).not.toHaveBeenCalled()
    expect(test).toHaveBeenCalledWith({ automationId: 'a-1', recordId: 'r-1', body: undefined })
    const result = screen.getByRole('status')
    expect(within(result).getAllByText('Succeeded').length).toBe(2)
  })

  it('shows the run history with step details', () => {
    renderModal()
    fireEvent.click(screen.getByRole('button', { name: 'Runs of Log tasks' }))
    fireEvent.click(screen.getByRole('button', { expanded: false }))
    expect(screen.getAllByText('The server answered 500.').length).toBeGreaterThan(0)
    expect(screen.getAllByText('Test').length).toBeGreaterThan(0)
  })

  it('speaks German', async () => {
    localStorage.setItem('deskdb_locale', 'de')
    await loadMessages('de')
    renderModal()
    expect(screen.getByRole('button', { name: 'Neue Automation' })).toBeTruthy()
  })
})
