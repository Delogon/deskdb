import { fireEvent, render, screen } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { useSession } from '../lib/api/queries'
import { useUpdateWorkspaceAi, useWorkspaceAi } from '../lib/api/workspaceAi'
import { I18nProvider } from '../lib/i18n'
import { WorkspaceAiModal } from './WorkspaceAiModal'

vi.mock('../lib/api/queries', () => ({ useSession: vi.fn() }))
vi.mock('../lib/api/workspaceAi', () => ({
  useWorkspaceAi: vi.fn(),
  useUpdateWorkspaceAi: vi.fn(),
}))
vi.mock('./Toast', () => ({ useToast: () => ({ notify: vi.fn() }) }))

const mutate = vi.fn()

function setup(role: string, state: Record<string, unknown> = {}) {
  vi.mocked(useSession).mockReturnValue({
    session: { workspaces: [{ id: 'ws-1', name: 'Home', role }] },
    loading: false,
  } as unknown as ReturnType<typeof useSession>)
  vi.mocked(useWorkspaceAi).mockReturnValue({
    data: {
      enabled: true,
      available: true,
      host: 'ai.example.org',
      hostLocal: false,
      monthlyTokenBudget: 0,
      personalData: false,
      ...state,
    },
    error: null,
  } as unknown as ReturnType<typeof useWorkspaceAi>)
  vi.mocked(useUpdateWorkspaceAi).mockReturnValue({
    mutate,
    reset: vi.fn(),
    isPending: false,
    error: null,
  } as unknown as ReturnType<typeof useUpdateWorkspaceAi>)
}

const renderModal = () =>
  render(
    <I18nProvider>
      <WorkspaceAiModal open onClose={vi.fn()} workspaceId="ws-1" />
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

describe('WorkspaceAiModal', () => {
  it('keeps personal data off until an owner confirms the provider', () => {
    setup('owner')
    renderModal()
    const box = screen.getByLabelText(
      'Personal data may be sent to the AI provider',
    ) as HTMLInputElement
    expect(box.checked).toBe(false)
    fireEvent.click(box)
    expect(
      screen.getByText(
        'ai.example.org is a hosted service. Personal data will leave this network.',
      ),
    ).toBeTruthy()
    expect(screen.getByText(/You are responsible for having a reason/)).toBeTruthy()
    const save = screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement
    expect(save.disabled).toBe(true)
    fireEvent.click(
      screen.getByLabelText('I confirm that personal data may be sent to ai.example.org'),
    )
    expect(save.disabled).toBe(false)
    fireEvent.click(save)
    expect(mutate.mock.calls[0]?.[0]).toMatchObject({
      personalData: true,
      personalDataHost: 'ai.example.org',
    })
  })

  it('shows the limit of searches by meaning', () => {
    setup('editor', { meaningSearchesPerMinute: 20 })
    renderModal()
    expect(screen.getByText(/Searches by meaning: up to 20 per minute/)).toBeTruthy()
  })

  it('says when the provider is on this network', () => {
    setup('owner', { host: 'localhost', hostLocal: true })
    renderModal()
    fireEvent.click(screen.getByLabelText('Personal data may be sent to the AI provider'))
    expect(
      screen.getByText('localhost is on this network. Personal data stays on it.'),
    ).toBeTruthy()
  })

  it('does not let anyone but an owner change it', () => {
    setup('editor')
    renderModal()
    expect(
      (screen.getByLabelText('Personal data may be sent to the AI provider') as HTMLInputElement)
        .disabled,
    ).toBe(true)
    expect(screen.queryByRole('button', { name: 'Save' })).toBeNull()
  })
})
