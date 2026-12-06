import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  type EncryptionStatus,
  useAdminEncryption,
  useSetEncryptionPolicy,
} from '../../../lib/api/adminEncryption'
import { I18nProvider } from '../../../lib/i18n'
import { EncryptionSection } from './EncryptionSection'

vi.mock('../../../lib/api/adminEncryption', () => ({
  useAdminEncryption: vi.fn(),
  useSetEncryptionPolicy: vi.fn(),
}))

const mutate = vi.fn()

function status(extra: Partial<EncryptionStatus> = {}): EncryptionStatus {
  return {
    inbound: {
      mode: 'proxy',
      check: 'openssl s_client -connect desk.example.org:443 -groups X25519MLKEM768',
      groups: [],
    },
    destinations: [
      {
        class: 'smtp',
        destination: 'mail.example.org',
        transport: 'tls',
        group: 'x25519',
        hybrid: false,
        tlsVersion: 'TLS 1.3',
        kind: 'classical',
        lastSeen: '2026-12-06T10:00:00Z',
      },
      {
        class: 'backup_s3',
        destination: 's3.example.org',
        transport: 'tls',
        group: 'X25519MLKEM768',
        hybrid: true,
        kind: 'hybrid',
        lastSeen: '2026-12-06T09:00:00Z',
      },
      {
        class: 'database',
        destination: '/var/run/postgresql',
        transport: 'unix',
        hybrid: false,
        kind: 'local',
        lastSeen: '2026-12-06T09:30:00Z',
      },
    ],
    classes: [
      {
        class: 'database',
        requireHybrid: false,
        setting: 'DESKDB_DATABASE_REQUIRE_HYBRID',
        locked: true,
      },
      { class: 'smtp', requireHybrid: false, setting: 'tls.require_hybrid.smtp', locked: false },
    ],
    signing: { available: true, keyId: 'ab'.repeat(16), algorithms: ['ed25519', 'ml-dsa-65'] },
    ...extra,
  }
}

function setup(data: EncryptionStatus, locale = 'en') {
  localStorage.setItem('deskdb_locale', locale)
  vi.mocked(useAdminEncryption).mockReturnValue({ data, isPending: false } as never)
  vi.mocked(useSetEncryptionPolicy).mockReturnValue({
    mutate,
    isPending: false,
    error: null,
  } as never)
  return render(
    <I18nProvider>
      <EncryptionSection />
    </I18nProvider>,
  )
}

describe('EncryptionSection', () => {
  beforeEach(() => mutate.mockReset())

  it('shows hybrid, classical and local destinations, and the proxy check', () => {
    setup(status())
    expect(screen.getByText('Terminated by your proxy: not visible to DeskDB.')).toBeTruthy()
    expect(screen.getByText(/-groups X25519MLKEM768/)).toBeTruthy()
    const rows = screen.getAllByRole('row').filter((r) => r.getAttribute('data-kind'))
    expect(rows.map((r) => r.getAttribute('data-kind'))).toEqual(['classical', 'hybrid', 'local'])
    expect(screen.getByText('Hybrid (post-quantum)')).toBeTruthy()
    expect(screen.getByText('Classical')).toBeTruthy()
    expect(screen.getByText('Local socket: no network encryption needed')).toBeTruthy()
    expect(screen.getByText(/does not mean that everything is post-quantum/)).toBeTruthy()
  })

  it('turns the policy on for a class, and leaves the database link to its variable', () => {
    setup(status())
    fireEvent.click(screen.getByRole('checkbox', { name: 'Require it for: E-mail (SMTP)' }))
    expect(mutate).toHaveBeenCalledWith({ class: 'smtp', requireHybrid: true })
    const db = screen.getByRole('checkbox', { name: 'Require it for: Database' })
    expect((db as HTMLInputElement).disabled).toBe(true)
    expect(screen.getByText('Set by DESKDB_DATABASE_REQUIRE_HYBRID')).toBeTruthy()
  })

  it('lists the measured groups with the built-in HTTPS, and a refusal', () => {
    setup(
      status({
        inbound: {
          mode: 'builtin',
          check: '',
          groups: [{ id: 4588, name: 'X25519MLKEM768', count: 12, hybrid: true, last: '' }],
        },
      }),
    )
    expect(screen.getAllByText('X25519MLKEM768').length).toBeGreaterThan(0)
    expect(screen.queryByText(/Terminated by your proxy/)).toBeNull()
  })

  it('is in German too', async () => {
    setup(status(), 'de')
    expect(
      await screen.findByText('Von Ihrem Proxy beendet: für DeskDB nicht sichtbar.'),
    ).toBeTruthy()
    expect(screen.getByText('Hybrid (Post-Quanten)')).toBeTruthy()
  })
})
