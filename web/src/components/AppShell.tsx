import { Link, useNavigate } from '@tanstack/react-router'
import {
  Accessibility,
  Bell,
  Building2,
  ChevronDown,
  Command,
  Globe,
  KeyRound,
  LogOut,
  Menu as MenuIcon,
  Monitor,
  Moon,
  ScrollText,
  Search,
  ShieldAlert,
  ShieldCheck,
  Sun,
  Trash2,
  User,
  Users,
} from 'lucide-react'
import { lazy, type ReactNode, Suspense, useEffect, useMemo, useState } from 'react'
import { useA11y } from '../lib/a11y'
import { useUnreadNotifications } from '../lib/api/notifications'
import { useBaseSearch, useBases, useSession, useSignOut } from '../lib/api/queries'
import { useSearchMode, useSearchModes } from '../lib/api/searchMeaning'
import { fill, useI18n } from '../lib/i18n'
import { initials } from '../lib/initials'
import { lazyDialog } from '../lib/lazyDialog'
import { usePermissions } from '../lib/permissions'
import { useInboxRealtime, useRealtimeState } from '../lib/realtime-context'
import { ssoErrorMessage, takeSearchParams } from '../lib/ssoErrors'
import { useTheme } from '../lib/theme'
import { useLocalePreference } from '../lib/useLocalePreference'
import { useMediaQuery } from '../lib/useMediaQuery'
import { localeNames, locales } from '../locales'
import { AlertBanner } from './AlertBanner'
import { ApiTokensModal } from './ApiTokensModal'
import { CommandPalette, type PaletteCommand } from './CommandPalette'
import { ConnectAgentModal } from './ConnectAgentModal'
import { LogoMark } from './LogoMark'
import { MembersModal } from './MembersModal'
import { NotificationsPanel, type NotificationsView } from './NotificationsPanel'
import { ReadOnlyBanner } from './ReadOnlyBanner'
import { ShellMenu, type ShellMenuSection } from './ShellMenu'
import { useToast } from './Toast'
import { TrashModal } from './TrashModal'

// Loaded when first opened: the first load of a base has a budget.
const AccountModal = lazyDialog(() => import('./AccountModal').then((m) => m.AccountModal))

const AuditLogModal = lazyDialog(() => import('./AuditLogModal').then((m) => m.AuditLogModal))
const WorkspaceAiModal = lazyDialog(() =>
  import('./WorkspaceAiModal').then((m) => m.WorkspaceAiModal),
)
const WorkspaceTimeZoneModal = lazyDialog(() =>
  import('./WorkspaceTimeZoneModal').then((m) => m.WorkspaceTimeZoneModal),
)
const PageCommands = lazy(() =>
  import('../pages/base/PagesSidebar').then((m) => ({ default: m.PageCommands })),
)

const deskIconButton =
  'inline-flex h-8 w-8 items-center justify-center rounded-lg text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
const phoneIconButton =
  'inline-flex h-11 w-11 items-center justify-center rounded-lg hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'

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
  const [pageCommands, setPageCommands] = useState<readonly PaletteCommand[]>([])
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
  const [timeZoneOpen, setTimeZoneOpen] = useState(false)
  const [notificationsOpen, setNotificationsOpen] = useState(false)
  const [notificationsView, setNotificationsView] = useState<NotificationsView>('inbox')
  const unreadNotifications = useUnreadNotifications(Boolean(session)).data ?? 0
  useInboxRealtime(session?.user.id)
  const searchModes = useSearchModes(searchBaseId)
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
      ...(searchBaseId ? pageCommands : []),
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
      },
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
  }, [
    extraCommands,
    searchBaseId,
    pageCommands,
    bases.data,
    t,
    navigate,
    setTheme,
    setLocale,
    session,
    signOut,
    mayReadAudit,
  ])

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

  const isDesktop = useMediaQuery('(min-width: 768px)')
  const { screenReaderMode, setScreenReaderMode } = useA11y()
  const openNotifications = () => {
    setNotificationsView('inbox')
    setNotificationsOpen(true)
  }
  const notificationsLabel =
    unreadNotifications > 0
      ? `${t.notifications}: ${fill(t.notificationsUnreadCount, { count: unreadNotifications })}`
      : t.notifications
  const doSignOut = () => {
    signOut.mutate(undefined, {
      onSettled: () => {
        void navigate({ to: '/sign-in' })
      },
    })
  }
  const icon = 'h-4 w-4'
  const workspaceSection: ShellMenuSection = {
    id: 'workspace',
    label: t.workspace,
    items: [
      {
        id: 'members',
        label: t.members,
        icon: <Users className={icon} />,
        onSelect: () => setMembersOpen(true),
      },
      ...(mayReadAudit
        ? [
            {
              id: 'audit',
              label: t.auditLog,
              icon: <ScrollText className={icon} />,
              onSelect: () => setAuditOpen(true),
            },
          ]
        : []),
      {
        id: 'trash',
        label: t.trash,
        icon: <Trash2 className={icon} />,
        onSelect: () => setTrashOpen(true),
      },
    ],
  }
  const themeIcons = { system: Monitor, light: Sun, dark: Moon } as const
  const themeLabels = { system: t.themeSystem, light: t.themeLight, dark: t.themeDark } as const
  const accountSections: ShellMenuSection[] = [
    {
      id: 'account',
      label: session?.user.email,
      items: [
        {
          id: 'account',
          label: t.account,
          icon: <User className={icon} />,
          onSelect: () => setAccountOpen(true),
        },
        {
          id: 'tokens',
          label: t.apiTokens,
          icon: <KeyRound className={icon} />,
          onSelect: () => setTokensOpen(true),
        },
        {
          id: 'screen-reader',
          label: t.a11yScreenReaderMode,
          icon: <Accessibility className={icon} />,
          checked: screenReaderMode,
          onSelect: () => setScreenReaderMode(!screenReaderMode),
        },
      ],
    },
    {
      id: 'theme',
      label: t.theme,
      items: (['system', 'light', 'dark'] as const).map((value) => {
        const Icon = themeIcons[value]
        return {
          id: `theme-${value}`,
          label: themeLabels[value],
          icon: <Icon className={icon} />,
          checked: theme === value,
          radio: true,
          onSelect: () => setTheme(value),
        }
      }),
    },
    {
      id: 'language',
      label: t.language,
      items: locales.map((code) => ({
        id: `lang-${code}`,
        label: localeNames[code],
        icon: <Globe className={icon} />,
        checked: locale === code,
        radio: true,
        onSelect: () => setLocale(code),
      })),
    },
    {
      id: 'sign-out',
      items: [
        {
          id: 'sign-out',
          label: t.signOut,
          icon: <LogOut className={icon} />,
          danger: true,
          onSelect: doSignOut,
        },
      ],
    },
  ]

  const userInitials = initials(session?.user.name?.trim() || session?.user.email?.trim() || '')

  return (
    <div className="flex h-full min-h-0 flex-col bg-[var(--db-bg)] text-[var(--db-text)]">
      <a
        href="#main-content"
        className="sr-only focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-50 focus:rounded-md focus:bg-[var(--db-accent)] focus:px-3 focus:py-1.5 focus:text-sm focus:font-medium focus:text-[var(--db-accent-text)] focus:shadow-lg"
      >
        {t.skipToContent}
      </a>

      <header className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 md:gap-3 md:px-3.5">
        <div className="flex min-w-0 flex-1 items-center gap-1.5 md:gap-2.5">
          <Link
            to="/"
            aria-label={isDesktop ? undefined : t.appName}
            className="inline-flex shrink-0 items-center gap-2 rounded-lg px-1.5 py-1 text-sm font-semibold tracking-tight transition-colors hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            <span className="flex h-6 w-6 items-center justify-center rounded-md bg-[var(--db-accent)] text-[var(--db-accent-text)] shadow-xs">
              <LogoMark className="h-3.5 w-3.5" />
            </span>
            <span className="hidden md:inline">{t.appName}</span>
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
                className="min-w-0 max-w-40 truncate rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1 text-xs font-medium text-[var(--db-text)] transition-colors hover:border-[var(--db-text-muted)]/50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] max-md:min-h-11 md:max-w-48"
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

        <div className="flex shrink-0 items-center gap-1">
          {isDesktop ? (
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
              <span>{t.search}</span>
              <kbd className="rounded border border-[var(--db-border)] bg-[var(--db-surface)] px-1 py-0.5 font-sans text-[10px] leading-none">
                ⌘K
              </kbd>
            </button>
          ) : (
            <button
              type="button"
              onClick={() => setPaletteOpen(true)}
              aria-label={`${t.search}, ${t.commandPalette}`}
              className={`${phoneIconButton} text-[var(--db-text-muted)]`}
            >
              <Search aria-hidden="true" className="h-5 w-5" />
            </button>
          )}

          {isDesktop ? (
            <>
              <span
                className="inline-flex items-center gap-1.5 rounded-full border border-[var(--db-border-subtle)] bg-[var(--db-bg)] px-2.5 py-1 text-[11px] font-medium text-[var(--db-text-muted)]"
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

              <div aria-hidden="true" className="mx-1 h-4 w-px bg-[var(--db-border-subtle)]" />

              <button
                type="button"
                onClick={openNotifications}
                aria-label={notificationsLabel}
                title={t.notifications}
                className={`relative ${deskIconButton}`}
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

              {session?.user.isAdmin ? (
                <Link
                  to="/admin"
                  aria-label={t.admin}
                  title={t.admin}
                  className="inline-flex h-8 items-center gap-1 rounded-lg px-2 text-xs font-medium text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
                >
                  <ShieldCheck aria-hidden="true" className="h-4 w-4" />
                  <span>{t.admin}</span>
                </Link>
              ) : null}

              <ShellMenu
                trigger={
                  <>
                    <Building2 aria-hidden="true" className="h-4 w-4" />
                    <span>{t.workspace}</span>
                    <ChevronDown aria-hidden="true" className="h-3.5 w-3.5" />
                  </>
                }
                triggerProps={{
                  'aria-label': t.workspaceMenu,
                  title: t.workspaceMenu,
                  className:
                    'inline-flex h-8 items-center gap-1.5 rounded-lg px-2 text-xs font-medium text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]',
                }}
                sections={[workspaceSection]}
              />

              <ShellMenu
                trigger={
                  userInitials ? (
                    <span className="text-[11px] font-semibold">{userInitials}</span>
                  ) : (
                    <User aria-hidden="true" className="h-4 w-4" />
                  )
                }
                triggerProps={{
                  // The visible initials are part of the name (WCAG 2.5.3, label in name).
                  'aria-label': `${userInitials}, ${t.account}`.replace(/^, /, ''),
                  title: session?.user.name || session?.user.email,
                  className:
                    'ml-0.5 inline-flex h-7 w-7 items-center justify-center rounded-full bg-[var(--db-accent-soft)] text-[var(--db-accent)] transition hover:opacity-90 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]',
                }}
                sections={accountSections}
              />
            </>
          ) : (
            <ShellMenu
              trigger={<MenuIcon aria-hidden="true" className="h-5 w-5" />}
              triggerProps={{
                'aria-label': t.menu,
                className: `${phoneIconButton} relative text-[var(--db-text)]`,
              }}
              sections={[
                {
                  id: 'phone-top',
                  items: [
                    {
                      id: 'notifications',
                      label:
                        unreadNotifications > 0
                          ? `${t.notifications} (${unreadNotifications})`
                          : t.notifications,
                      icon: <Bell className="h-4 w-4" />,
                      onSelect: openNotifications,
                    },
                    ...(session?.user.isAdmin
                      ? [
                          {
                            id: 'admin',
                            label: t.admin,
                            icon: <ShieldCheck className="h-4 w-4" />,
                            onSelect: () => {
                              void navigate({ to: '/admin' })
                            },
                          },
                        ]
                      : []),
                  ],
                },
                workspaceSection,
                ...accountSections,
              ]}
            />
          )}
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

      {paletteOpen && searchBaseId ? (
        <Suspense>
          <PageCommands baseId={searchBaseId} onCommands={setPageCommands} />
        </Suspense>
      ) : null}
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
