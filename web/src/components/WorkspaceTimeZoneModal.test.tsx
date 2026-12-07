import { fireEvent, render, screen } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { useSession } from '../lib/api/queries'
import { useUpdateWorkspaceTimeZone } from '../lib/api/workspaceTimeZone'
import { I18nProvider } from '../lib/i18n'
import { WorkspaceTimeZoneModal } from './WorkspaceTimeZoneModal'

vi.mock('../lib/api/queries', () => ({ useSession: vi.fn() }))
vi.mock('../lib/api/workspaceTimeZone', () => ({ useUpdateWorkspaceTimeZone: vi.fn() }))
vi.mock('./Toast', () => ({ useToast: () => ({ notify: vi.fn() }) }))

const mutate = vi.fn()

function setup(capabilities: string[]) {
  vi.mocked(useSession).mockReturnValue({
    session: {
      workspaces: [{ id: 'ws-1', name: 'Home', role: 'admin', timeZone: 'UTC', capabilities }],
    },
    loading: false,
  } as unknown as ReturnType<typeof useSession>)
  vi.mocked(useUpdateWorkspaceTimeZone).mockReturnValue({
    mutate,
    reset: vi.fn(),
    isPending: false,
    error: null,
  } as unknown as ReturnType<typeof useUpdateWorkspaceTimeZone>)
}

const renderModal = () =>
  render(
    <I18nProvider>
      <WorkspaceTimeZoneModal open onClose={vi.fn()} workspaceId="ws-1" />
    </I18nProvider>,
  )

beforeAll(() => {
  HTMLDialogElement.prototype.showModal ||= function () {
    this.setAttribute('open', '')
  }
  HTMLDialogElement.prototype.close ||= function () {
    this.removeAttribute('open')
  }
})
beforeEach(() => mutate.mockReset())

describe('WorkspaceTimeZoneModal', () => {
  it('shows the zone and saves a new one', () => {
    setup(['workspace.update'])
    renderModal()
    const input = screen.getByLabelText('Time zone') as HTMLInputElement
    expect(input.value).toBe('UTC')
    const save = screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement
    expect(save.disabled).toBe(true)
    fireEvent.change(input, { target: { value: 'Europe/Berlin' } })
    fireEvent.click(save)
    expect(mutate.mock.calls[0]?.[0]).toBe('Europe/Berlin')
  })

  it('is read only without the right to update the workspace', () => {
    setup([])
    renderModal()
    expect((screen.getByLabelText('Time zone') as HTMLInputElement).disabled).toBe(true)
    expect(screen.getByText('Only an owner or admin can change the time zone.')).toBeTruthy()
  })
})
