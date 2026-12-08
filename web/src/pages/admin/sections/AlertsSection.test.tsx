import { fireEvent, render, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  type AlertView,
  type ChannelSettings,
  useAcknowledgeAlert,
  useAdminAlerts,
  useAlertChannels,
  useTestAlertChannels,
  useUpdateAlertChannels,
} from '../../../lib/api/adminAlerts'
import { I18nProvider } from '../../../lib/i18n'
import { loadMessages } from '../../../locales'
import { AlertsSection, AlertText } from './AlertsSection'

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children, params, ...rest }: { children: ReactNode; params?: { section: string } }) => (
    <a href={`/admin/${params?.section}`} {...(rest as object)}>
      {children}
    </a>
  ),
}))
vi.mock('../../../lib/api/adminAlerts', async (original) => ({
  ...(await original<typeof import('../../../lib/api/adminAlerts')>()),
  useAdminAlerts: vi.fn(),
  useAcknowledgeAlert: vi.fn(),
  useAlertChannels: vi.fn(),
  useUpdateAlertChannels: vi.fn(),
  useTestAlertChannels: vi.fn(),
}))

const acknowledge = vi.fn()
const save = vi.fn()
const runTest = vi.fn()

const alert: AlertView = {
  id: 'a-1',
  key: 'backup.failed',
  severity: 'critical',
  title: 'A backup failed',
  message: 'The backup failed.\nError: disk full',
  args: {},
  path: '/admin/backups',
  firstSeenAt: '2026-12-05T03:00:00Z',
  lastSeenAt: '2026-12-05T03:00:00Z',
}

const channels: ChannelSettings = {
  emailEnabled: true,
  webhookUrl: '',
  webhookSecretSet: false,
  ntfySet: false,
  heartbeatSet: false,
  language: 'en',
  canStoreSecrets: true,
  canCall: true,
}

function setup(
  opts: {
    open?: AlertView[]
    history?: AlertView[]
    channels?: ChannelSettings
    saved?: unknown
  } = {},
) {
  vi.mocked(useAdminAlerts).mockReturnValue({
    data: { open: opts.open ?? [], history: opts.history ?? [] },
    isPending: false,
    error: null,
  } as never)
  vi.mocked(useAcknowledgeAlert).mockReturnValue({ mutate: acknowledge, isPending: false } as never)
  vi.mocked(useAlertChannels).mockReturnValue({
    data: opts.channels ?? channels,
    error: null,
  } as never)
  vi.mocked(useUpdateAlertChannels).mockReturnValue({
    mutate: save,
    isPending: false,
    error: null,
  } as never)
  vi.mocked(useTestAlertChannels).mockReturnValue({
    mutate: runTest,
    isPending: false,
    error: null,
    data: undefined,
  } as never)
  return render(
    <I18nProvider>
      <AlertsSection />
    </I18nProvider>,
  )
}

describe('AlertsSection', () => {
  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
    for (const f of [acknowledge, save, runTest]) f.mockReset()
  })

  it('lists open alerts and acknowledges one', () => {
    setup({ open: [alert] })
    expect(screen.getByText('A backup failed')).toBeTruthy()
    expect(screen.getByText('backup.failed')).toBeTruthy()
    expect(screen.getByRole('link', { name: 'Fix' }).getAttribute('href')).toBe('/admin/backups')
    fireEvent.click(screen.getByRole('button', { name: 'Acknowledge' }))
    expect(acknowledge).toHaveBeenCalledWith('a-1')
  })

  it('says so when nothing is open and shows the history without actions', () => {
    setup({ history: [{ ...alert, clearedAt: '2026-12-05T05:00:00Z' }] })
    expect(screen.getByText('No open alerts.')).toBeTruthy()
    expect(screen.getByText('A backup failed')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Acknowledge' })).toBeNull()
  })

  it('saves the channels, sending a stored URL only when it is typed or removed', () => {
    setup({ channels: { ...channels, ntfySet: true, ntfyHost: 'https://ntfy.sh' } })
    expect(screen.getByText('A URL is stored for https://ntfy.sh.')).toBeTruthy()
    fireEvent.change(screen.getByLabelText('Webhook URL'), {
      target: { value: 'https://example.org/hook' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(save).toHaveBeenCalledTimes(1)
    expect(save.mock.calls[0]?.[0]).toMatchObject({
      emailEnabled: true,
      webhookUrl: 'https://example.org/hook',
      language: 'en',
    })
    // The push URL is neither sent nor cleared while nobody touched it.
    expect(save.mock.calls[0]?.[0]).not.toHaveProperty('ntfyUrl')

    fireEvent.click(screen.getByLabelText('Remove it'))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(save.mock.calls[1]?.[0]).toMatchObject({ ntfyUrl: '' })
  })

  it('turns e-mail off and runs the test', () => {
    setup()
    fireEvent.click(screen.getByLabelText('E-mail every instance admin'))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(save.mock.calls[0]?.[0]).toMatchObject({ emailEnabled: false })
    fireEvent.click(screen.getByRole('button', { name: 'Send a test' }))
    expect(runTest).toHaveBeenCalled()
  })

  it('explains that secrets need a key on the server', () => {
    setup({ channels: { ...channels, canStoreSecrets: false } })
    expect(screen.getByText(/DESKDB_SECRET_KEY/)).toBeTruthy()
    expect((screen.getByLabelText('Push URL (ntfy)') as HTMLInputElement).disabled).toBe(true)
  })

  it('has a German text for every alerts string', async () => {
    const de = await loadMessages('de')
    const en = await loadMessages('en')
    for (const key of Object.keys(en).filter((k) => k.startsWith('alerts'))) {
      expect(de[key as keyof typeof de], key).toBeTruthy()
      // Product and protocol names read the same in both languages.
      if (!/^alertsChannel(Webhook|Ntfy|Heartbeat)$/.test(key)) {
        expect(de[key as keyof typeof de], key).not.toBe(en[key as keyof typeof en])
      }
    }
  })
})

describe('AlertText', () => {
  it('renders bullet lines as a list and code spans as code, without markup injection', () => {
    const { container } = render(
      <AlertText text={'Found 2:\n* Data checksums: `off`\n- <img src=x onerror=alert(1)>'} />,
    )
    expect(screen.getByText('Found 2:')).toBeTruthy()
    expect(container.querySelectorAll('li')).toHaveLength(2)
    expect(container.querySelector('code')?.textContent).toBe('off')
    expect(container.querySelector('img')).toBeNull()
    expect(container.textContent).not.toContain('* ')
    expect(container.textContent).toContain('<img src=x onerror=alert(1)>')
  })
})
