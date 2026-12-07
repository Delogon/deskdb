import { Link, useNavigate } from '@tanstack/react-router'
import {
  Bell,
  Command,
  Database,
  Globe,
  KeyRound,
  LogOut,
  Monitor,
  Moon,
  ScrollText,
  ShieldAlert,
  ShieldCheck,
  Sun,
  Trash2,
  Users,
} from 'lucide-react'
import { type ReactNode, useEffect, useMemo, useState } from 'react'
import { useUnreadNotifications } from '../lib/api/notifications'
import { useBaseSearch, useBases, useSession, useSignOut } from '../lib/api/queries'
import { useSearchMode, useSearchModes } from '../lib/api/searchMeaning'
import { fill, useI18n } from '../lib/i18n'
import { usePermissions } from '../lib/permissions'
import { useInboxRealtime, useRealtimeState } from '../lib/realtime-context'
import { ssoErrorMessage, takeSearchParams } from '../lib/ssoErrors'
import { useTheme } from '../lib/theme'
import { useLocalePreference } from '../lib/useLocalePreference'
import { localeNames, locales } from '../locales'
import { AccountModal } from './AccountModal'
import { AlertBanner } from './AlertBanner'
import { ApiTokensModal } from './ApiTokensModal'
import { AuditLogModal } from './AuditLogModal'
import { CommandPalette, type PaletteCommand } from './CommandPalette'
import { ConnectAgentModal } from './ConnectAgentModal'
import { MembersModal } from './MembersModal'
import { NotificationsPanel, type NotificationsView } from './NotificationsPanel'
import { ReadOnlyBanner } from './ReadOnlyBanner'
import { useToast } from './Toast'
import { TrashModal } from './TrashModal'
import { WorkspaceAiModal } from './WorkspaceAiModal'
import { WorkspaceTimeZoneModal } from './WorkspaceTimeZoneModal' // M7 fix C7

export function AppShell({
  workspaceId,
  onSelectWorkspace,
  extraCommands = [],
  searchBaseId,
  children,
}: {
  workspaceId: string | undefined
  onSelectWorkspace?: (id: string) => void
  extraCommands?: readonly PaletteCommand[]
  /** The base whose records and names the command palette searches for the typed text. */
  searchBaseId?: string
  children: ReactNode
}) {
  const { t, locale } = useI18n()
  const { theme, setTheme } = useTheme()
  const { session } = useSession()
  const setLocale = useLocalePreference(session?.user.locale)
  const signOut = useSignOut()
  const navigate = useNavigate()
  const rtState = useRealtimeState()
  const bases = useBases(workspaceId)
  const mayReadAudit = usePermissions(workspaceId).can('audit.read')

  const [paletteOpen, setPaletteOpen] = useState(false)
  const [paletteQuery, setPaletteQuery] = useState('')
  const [trashOpen, setTrashOpen] = useState(false)
  const [membersOpen, setMembersOpen] = useState(false)
  const [auditOpen, setAuditOpen] = useState(false)
  const [accountOpen, setAccountOpen] = useState(false)
  const [accountError, setAccountError] = useState<string | undefined>()
  // A workspace that requires a second factor refuses this session until it has one.
  const needsSecondFactor =
    !!session &&
    !session.security?.twoFactor &&
    (session.workspaces ?? []).some(
      (w) => w.requireTwoFactor && (workspaceId === undefined || w.id === workspaceId),
    )
  const [tokensOpen, setTokensOpen] = useState(false)
  const [connectOpen, setConnectOpen] = useState(false)
  const [workspaceAiOpen, setWorkspaceAiOpen] = useState(false)
  const [timeZoneOpen, setTimeZoneOpen] = useState(false) // M7 fix C7
  const [notificationsOpen, setNotificationsOpen] = useState(false)
  const [notificationsView, setNotificationsView] = useState<NotificationsView>('inbox')
  const unreadNotifications = useUnreadNotifications(Boolean(session)).data ?? 0
  useInboxRealtime(session?.user.id)
  const searchModes = useSearchModes(searchBaseId) // M7-D16
  const [searchMode, setSearchMode] = useSearchMode(session?.user.id, searchModes.data?.modes)
  const baseSearch = useBaseSearch(searchBaseId, paletteQuery, searchMode)
  const { notify } = useToast()

  // Coming back from linking a provider, the server names the outcome in the address.
  useEffect(() => {
    const back = takeSearchParams(['account', 'linked', 'error'])
    if (back.account !== 'identities' && back.account !== 'security') return
    setAccountOpen(true)
    if (back.error) {
      setAccountError(ssoErrorMessage(back.error, t))
    } else if (back.linked) {
      notify(fill(t.accountLinked, { provider: back.linked }))
    }
  }, [notify, t])

  // A link in a notification e-mail opens the inbox or its settings.
  useEffect(() => {
    const { notifications } = takeSearchParams(['notifications'])
    if (notifications === 'open' || notifications === 'preferences') {
      setNotificationsView(notifications === 'open' ? 'inbox' : 'preferences')
      setNotificationsOpen(true)
    }
  }, [])

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        setPaletteOpen((open) => !open)
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [])

  const commands = useMemo<PaletteCommand[]>(() => {
    const items: PaletteCommand[] = [
      ...extraCommands,
      ...(bases.data ?? []).map((base) => ({
        id: `base:${base.id}`,
        label: `${base.icon ? `${base.icon} ` : ''}${base.name}`,
        group: t.basesTitle,
        onSelect: () => {
          void navigate({ to: '/bases/$baseId', params: { baseId: base.id } })
        },
      })),
      {
        id: 'nav:home',
        label: t.backToWorkspace,
        group: t.workspace,
        onSelect: () => {
          void navigate({ to: '/' })
        },
      },
      {
        id: 'action:trash',
        label: t.trash,
        group: t.workspace,
        onSelect: () => setTrashOpen(true),
      },
      {
        id: 'action:notifications',
        label: t.notifications,
        group: t.workspace,
        onSelect: () => {
          setNotificationsView('inbox')
          setNotificationsOpen(true)
        },
      },
      {
        id: 'action:members',
        label: t.members,
        group: t.workspace,
        onSelect: () => setMembersOpen(true),
      },
      ...(mayReadAudit
        ? [
            {
              id: 'action:audit',
              label: t.auditLog,
              group: t.workspace,
              onSelect: () => setAuditOpen(true),
            },
          ]
        : []),
      ...(session?.user.isAdmin
        ? [
            {
              id: 'nav:admin',
              label: t.admin,
              group: t.workspace,
              onSelect: () => {
                void navigate({ to: '/admin' })
              },
            },
          ]
        : []),
      {
        id: 'action:account',
        label: t.account,
        group: session?.user.email ?? '',
        onSelect: () => setAccountOpen(true),
      },
      {
        id: 'action:connect-agent',
        label: t.connectAgentEntry,
        group: t.workspace,
        onSelect: () => setConnectOpen(true),
      },
      {
        id: 'action:workspace-ai',
        label: t.workspaceAiEntry,
        group: t.workspace,
        onSelect: () => setWorkspaceAiOpen(true),
      },
      {
        id: 'action:workspace-time-zone',
        label: t.workspaceTimeZoneEntry,
        group: t.workspace,
        onSelect: () => setTimeZoneOpen(true),
      }, // M7 fix C7
      {
        id: 'action:api-tokens',
        label: t.apiTokens,
        group: t.workspace,
        onSelect: () => setTokensOpen(true),
      },
      {
        id: 'theme:system',
        label: t.themeSystem,
        group: t.theme,
        onSelect: () => setTheme('system'),
      },
      {
        id: 'theme:light',
        label: t.themeLight,
        group: t.theme,
        onSelect: () => setTheme('light'),
      },
      {
        id: 'theme:dark',
        label: t.themeDark,
        group: t.theme,
        onSelect: () => setTheme('dark'),
      },
      ...locales.map((code) => ({
        id: `lang:${code}`,
        label: localeNames[code],
        group: t.language,
        onSelect: () => setLocale(code),
      })),
      {
        id: 'action:sign-out',
        label: t.signOut,
        group: session?.user.email ?? '',
        onSelect: () => {
          signOut.mutate(undefined, {
            onSettled: () => {
              void navigate({ to: '/sign-in' })
            },
          })
        },
      },
    ]
    return items
  }, [extraCommands, bases.data, t, navigate, setTheme, setLocale, session, signOut, mayReadAudit])

  const rtLabel =
    rtState === 'open'
      ? t.realtimeOpen
      : rtState === 'connecting'
        ? t.realtimeConnecting
        : rtState === 'retrying'
          ? t.realtimeRetrying
          : rtState === 'ended'
            ? t.realtimeEnded
            : t.realtimeIdle

  const cycleTheme = () => {
    setTheme(theme === 'system' ? 'light' : theme === 'light' ? 'dark' : 'system')
  }

  const userInitials = useMemo(() => {
    const raw = session?.user.name?.trim() || session?.user.email?.trim() || ''
    if (!raw) return ''
    const parts = raw.split(/\s+/).filter(Boolean)
    if (parts.length >= 2) {
      return `${parts[0]?.[0] ?? ''}${parts[1]?.[0] ?? ''}`.toUpperCase()
    }
    return raw.slice(0, 2).toUpperCase()
  }, [session?.user.name, session?.user.email])

  return (
    <div className="flex h-full min-h-0 flex-col bg-[var(--db-bg)] text-[var(--db-text)]">
      <a
        href="#main-content"
        className="sr-only focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-50 focus:rounded-md focus:bg-[var(--db-accent)] focus:px-3 focus:py-1.5 focus:text-sm focus:font-medium focus:text-[var(--db-accent-text)] focus:shadow-lg"
      >
        {t.skipToContent}
      </a>

      <header className="flex h-12 shrink-0 items-center justify-between gap-3 border-b border-[var(--db-border)] bg-[var(--db-surface)] px-3.5">
        <div className="flex min-w-0 items-center gap-2.5">
          <Link
            to="/"
            className="inline-flex items-center gap-2 rounded-lg px-1.5 py-1 text-sm font-semibold tracking-tight transition-colors hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            <span className="flex h-6 w-6 items-center justify-center rounded-md bg-[var(--db-accent)] text-[var(--db-accent-text)] shadow-xs">
              <Database aria-hidden="true" className="h-3.5 w-3.5" />
            </span>
            <span>{t.appName}</span>
          </Link>

          {session?.workspaces && session.workspaces.length > 0 ? (
            <>
              <span aria-hidden="true" className="text-[var(--db-border)]">
                /
              </span>
              <select
                aria-label={t.workspace}
                value={workspaceId ?? session.workspaces[0]?.id ?? ''}
                onChange={(e) => onSelectWorkspace?.(e.target.value)}
                className="max-w-48 truncate rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1 text-xs font-medium text-[var(--db-text)] transition-colors hover:border-[var(--db-text-muted)]/50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
              >
                {session.workspaces.map((ws) => (
                  <option key={ws.id} value={ws.id}>
                    {ws.name}
                  </option>
                ))}
              </select>
            </>
          ) : null}
        </div>

        <div className="flex items-center gap-1">
          <button
            type="button"
            onClick={() => setPaletteOpen(true)}
            // The name starts with the visible text (WCAG 2.5.3, label in name) and still says
            // what opens; the shortcut is announced through aria-keyshortcuts.
            aria-label={`${t.search} ⌘K, ${t.commandPalette}`}
            aria-keyshortcuts="Meta+K Control+K"
            className="inline-flex min-h-8 items-center gap-2 rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1 text-xs text-[var(--db-text-muted)] transition-colors hover:border-[var(--db-text-muted)]/40 hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            <Command aria-hidden="true" className="h-3.5 w-3.5" />
            <span className="hidden sm:inline">{t.search}</span>
            <kbd className="rounded border border-[var(--db-border)] bg-[var(--db-surface)] px-1 py-0.5 font-sans text-[10px] leading-none">
              ⌘K
            </kbd>
          </button>

          <span
            className="hidden items-center gap-1.5 rounded-full border border-[var(--db-border-subtle)] bg-[var(--db-bg)] px-2.5 py-1 text-[11px] font-medium text-[var(--db-text-muted)] md:inline-flex"
            aria-live="polite"
          >
            <span
              aria-hidden="true"
              className={`h-2 w-2 rounded-full ${
                rtState === 'open'
                  ? 'bg-[var(--db-success)]'
                  : rtState === 'retrying' || rtState === 'connecting'
                    ? 'bg-[var(--db-warning)] motion-safe:animate-pulse'
                    : 'bg-[var(--db-text-muted)]/40'
              }`}
            />
            {rtLabel}
          </span>

          <div
            aria-hidden="true"
            className="mx-1 hidden h-4 w-px bg-[var(--db-border-subtle)] sm:block"
          />

          <button
            type="button"
            onClick={() => {
              setNotificationsView('inbox')
              setNotificationsOpen(true)
            }}
            aria-label={
              unreadNotifications > 0
                ? `${t.notifications}: ${fill(t.notificationsUnreadCount, { count: unreadNotifications })}`
                : t.notifications
            }
            title={t.notifications}
            className="relative inline-flex h-8 w-8 items-center justify-center rounded-lg text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            <Bell aria-hidden="true" className="h-4 w-4" />
            {unreadNotifications > 0 ? (
              <span
                aria-hidden="true"
                className="absolute -top-0.5 -right-0.5 min-w-4 rounded-full bg-[var(--db-accent)] px-1 text-center text-[10px] leading-4 font-semibold text-[var(--db-accent-text)]"
              >
                {unreadNotifications > 99 ? '99+' : unreadNotifications}
              </span>
            ) : null}
          </button>

          <button
            type="button"
            onClick={() => setMembersOpen(true)}
            aria-label={t.members}
            title={t.members}
            className="inline-flex h-8 w-8 items-center justify-center rounded-lg text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            <Users aria-hidden="true" className="h-4 w-4" />
          </button>

          <button
            type="button"
            onClick={() => setTokensOpen(true)}
            aria-label={t.apiTokens}
            title={t.apiTokens}
            className="inline-flex h-8 w-8 items-center justify-center rounded-lg text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            <KeyRound aria-hidden="true" className="h-4 w-4" />
          </button>

          {mayReadAudit ? (
            <button
              type="button"
              onClick={() => setAuditOpen(true)}
              aria-label={t.auditLog}
              title={t.auditLog}
              className="inline-flex h-8 w-8 items-center justify-center rounded-lg text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              <ScrollText aria-hidden="true" className="h-4 w-4" />
            </button>
          ) : null}

          {session?.user.isAdmin ? (
            <Link
              to="/admin"
              aria-label={t.admin}
              title={t.admin}
              className="inline-flex h-8 items-center gap-1 rounded-lg px-2 text-xs font-medium text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              <ShieldCheck aria-hidden="true" className="h-4 w-4" />
              <span className="hidden sm:inline">{t.admin}</span>
            </Link>
          ) : null}

          <button
            type="button"
            onClick={() => setTrashOpen(true)}
            aria-label={t.trash}
            title={t.trash}
            className="inline-flex h-8 w-8 items-center justify-center rounded-lg text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            <Trash2 aria-hidden="true" className="h-4 w-4" />
          </button>

          <button
            type="button"
            onClick={cycleTheme}
            aria-label={
              theme === 'system' ? t.themeSystem : theme === 'light' ? t.themeLight : t.themeDark
            }
            title={
              theme === 'system' ? t.themeSystem : theme === 'light' ? t.themeLight : t.themeDark
            }
            className="inline-flex h-8 w-8 items-center justify-center rounded-lg text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            {theme === 'light' ? (
              <Sun aria-hidden="true" className="h-4 w-4" />
            ) : theme === 'dark' ? (
              <Moon aria-hidden="true" className="h-4 w-4" />
            ) : (
              <Monitor aria-hidden="true" className="h-4 w-4" />
            )}
          </button>

          <button
            type="button"
            onClick={() =>
              setLocale(locales[(locales.indexOf(locale) + 1) % locales.length] ?? locale)
            }
            aria-label={`${t.language}: ${locale.toUpperCase()}`}
            title={`${t.language}: ${locale.toUpperCase()}`}
            className="inline-flex h-8 items-center gap-1 rounded-lg px-2 text-xs font-medium text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            <Globe aria-hidden="true" className="h-3.5 w-3.5" />
            <span>{locale.toUpperCase()}</span>
          </button>

          {userInitials ? (
            <button
              type="button"
              onClick={() => setAccountOpen(true)}
              // The visible initials are part of the name (WCAG 2.5.3, label in name).
              aria-label={`${userInitials}, ${t.account}`}
              title={session?.user.name || session?.user.email}
              className="ml-0.5 hidden h-7 w-7 items-center justify-center rounded-full bg-[var(--db-accent-soft)] text-[11px] font-semibold text-[var(--db-accent)] transition hover:opacity-90 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] sm:inline-flex"
            >
              {userInitials}
            </button>
          ) : null}

          <button
            type="button"
            onClick={() =>
              signOut.mutate(undefined, {
                onSettled: () => {
                  void navigate({ to: '/sign-in' })
                },
              })
            }
            aria-label={t.signOut}
            title={t.signOut}
            className="inline-flex h-8 w-8 items-center justify-center rounded-lg text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-danger-soft)] hover:text-[var(--db-danger)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            <LogOut aria-hidden="true" className="h-4 w-4" />
          </button>
        </div>
      </header>

      <ReadOnlyBanner isAdmin={Boolean(session?.user.isAdmin)} />
      <AlertBanner isAdmin={Boolean(session?.user.isAdmin)} />

      <main id="main-content" className="flex min-h-0 flex-1 flex-col">
        {needsSecondFactor ? (
          <div
            role="alert"
            className="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--db-border)] bg-[var(--db-surface-subtle)] px-4 py-3"
          >
            <div className="flex min-w-0 items-start gap-2">
              <ShieldAlert
                aria-hidden="true"
                className="mt-0.5 h-4 w-4 shrink-0 text-[var(--db-accent)]"
              />
              <div className="min-w-0">
                <p className="text-sm font-semibold">{t.twoFactorRequiredTitle}</p>
                <p className="text-xs text-[var(--db-text-muted)]">{t.twoFactorRequiredHint}</p>
              </div>
            </div>
            <button
              type="button"
              onClick={() => setAccountOpen(true)}
              className="rounded-lg bg-[var(--db-accent)] px-3 py-1.5 text-sm font-medium text-[var(--db-accent-text)] hover:opacity-95 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              {t.twoFactorRequiredSetUp}
            </button>
          </div>
        ) : null}
        {children}
      </main>

      <CommandPalette
        open={paletteOpen}
        onClose={() => setPaletteOpen(false)}
        commands={commands}
        search={baseSearch}
        onQueryChange={setPaletteQuery}
        searchModes={searchModes.data?.modes ?? undefined}
        searchMode={searchMode}
        onSearchModeChange={setSearchMode}
      />

      <NotificationsPanel
        open={notificationsOpen}
        onClose={() => setNotificationsOpen(false)}
        initialView={notificationsView}
        onOpenSecurity={() => setAccountOpen(true)}
      />
      <ApiTokensModal
        open={tokensOpen}
        onClose={() => setTokensOpen(false)}
        onConnectAgent={() => {
          setTokensOpen(false)
          setConnectOpen(true)
        }}
      />
      <ConnectAgentModal
        open={connectOpen}
        onClose={() => setConnectOpen(false)}
        workspaceId={workspaceId}
        baseId={searchBaseId}
      />
      <WorkspaceAiModal
        open={workspaceAiOpen}
        onClose={() => setWorkspaceAiOpen(false)}
        workspaceId={workspaceId ?? session?.workspaces?.[0]?.id}
      />
      <WorkspaceTimeZoneModal
        open={timeZoneOpen}
        onClose={() => setTimeZoneOpen(false)}
        workspaceId={workspaceId ?? session?.workspaces?.[0]?.id}
      />
      <TrashModal open={trashOpen} onClose={() => setTrashOpen(false)} workspaceId={workspaceId} />
      <AuditLogModal
        open={auditOpen}
        onClose={() => setAuditOpen(false)}
        workspaceId={workspaceId}
      />
      <MembersModal
        open={membersOpen}
        onClose={() => setMembersOpen(false)}
        workspaceId={workspaceId ?? session?.workspaces?.[0]?.id}
        onLeft={() => void navigate({ to: '/' })}
      />
      <AccountModal
        open={accountOpen}
        onClose={() => {
          setAccountOpen(false)
          setAccountError(undefined)
        }}
        error={accountError}
      />
    </div>
  )
}
