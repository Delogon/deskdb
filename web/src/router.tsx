import {
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  type RouterHistory,
  useNavigate,
  useRouterState,
} from '@tanstack/react-router'
import { lazy, Suspense, useEffect, useState } from 'react'
import { useSession, useSetupStatus } from './lib/api/queries'
import { useI18n } from './lib/i18n'
import { pendingOAuthRequest, rememberOAuthRequest, validRequestId } from './lib/oauthRedirect'
import { RealtimeProvider } from './lib/realtime-context'
import { useSetupKitPending } from './lib/setupKit'
import { validateViewSearch } from './lib/viewLocation'
import { validatePageSearch } from './pages/base/pageVariables'
import { NotFoundPage } from './pages/NotFoundPage'

const BaseOverviewPage = lazy(() =>
  import('./pages/BaseOverviewPage').then((m) => ({ default: m.BaseOverviewPage })),
)
const PagePage = lazy(() => import('./pages/base/PagePage').then((m) => ({ default: m.PagePage })))
const PublicFormPage = lazy(() =>
  import('./pages/PublicFormPage').then((m) => ({ default: m.PublicFormPage })),
)
const InvitePage = lazy(() => import('./pages/InvitePage').then((m) => ({ default: m.InvitePage })))
const BasePage = lazy(() => import('./pages/BasePage').then((m) => ({ default: m.BasePage })))
const UnsubscribePage = lazy(() =>
  import('./pages/UnsubscribePage').then((m) => ({ default: m.UnsubscribePage })),
)
const EnrolmentPage = lazy(() =>
  import('./pages/EnrolmentPage').then((m) => ({ default: m.EnrolmentPage })),
)
const SetupPage = lazy(() => import('./pages/SetupPage').then((m) => ({ default: m.SetupPage })))
const SignInPage = lazy(() => import('./pages/SignInPage').then((m) => ({ default: m.SignInPage })))
const WorkspacePage = lazy(() =>
  import('./pages/WorkspacePage').then((m) => ({ default: m.WorkspacePage })),
)

// Admin
const AdminPage = lazy(() =>
  import('./pages/admin/AdminPage').then((m) => ({ default: m.AdminPage })),
)
// The consent screen of an OAuth request
const OAuthConsentPage = lazy(() =>
  import('./pages/OAuthConsentPage').then((m) => ({ default: m.OAuthConsentPage })),
)
const SignUpPage = lazy(() => import('./pages/SignUpPage').then((m) => ({ default: m.SignUpPage })))
const VerifySignUpPage = lazy(() =>
  import('./pages/VerifySignUpPage').then((m) => ({ default: m.VerifySignUpPage })),
)
const ResetPasswordPage = lazy(() =>
  import('./pages/ResetPasswordPage').then((m) => ({ default: m.ResetPasswordPage })),
)

/**
 * Pages that work without an account: a public form, the unsubscribe link of
 * an e-mail, and sign-up and the password-reset link.
 */
function isPublicPath(pathname: string): boolean {
  return (
    pathname.startsWith('/forms/') ||
    pathname.startsWith('/unsubscribe/') ||
    pathname === '/sign-up' ||
    pathname === '/reset-password' ||
    pathname === '/verify-sign-up'
  )
}

/**
 * An instance admin without a second factor can do nothing else, so
 * the app shows the enrolment page until one is set up. The page stays until
 * the person has saved the recovery codes, which appear when the factor
 * exists and the server stops asking for it.
 */
function EnrolmentGate({ required, children }: { required: boolean; children: React.ReactNode }) {
  const [holding, setHolding] = useState(required)
  useEffect(() => {
    if (required) setHolding(true)
  }, [required])
  if (required || holding) return <EnrolmentPage onDone={() => setHolding(false)} />
  return children
}

function RootComponent() {
  const { t } = useI18n()
  const setup = useSetupStatus()
  const { session, loading: sessionLoading } = useSession()
  const navigate = useNavigate()
  const kitPending = useSetupKitPending() // Setup ends with the recovery kit
  const pathname = useRouterState({ select: (s) => s.location.pathname })
  const searchStr = useRouterState({ select: (s) => s.location.searchStr })

  useEffect(() => {
    if (isPublicPath(pathname)) return
    if (setup.isPending) return
    if (setup.data?.needsSetup) {
      if (pathname !== '/setup') {
        void navigate({ to: '/setup', replace: true })
      }
      return
    }
    if (pathname === '/setup') {
      if (kitPending) return
      void navigate({ to: session ? '/' : '/sign-in', replace: true })
      return
    }
    // An invitation is opened signed in or not.
    if (pathname === '/invite') return
    if (!sessionLoading && !session && pathname !== '/sign-in') {
      // An OAuth request waits for the sign-in and comes back after it.
      if (pathname === '/oauth/consent') {
        const id = new URLSearchParams(searchStr).get('request')
        if (validRequestId(id)) rememberOAuthRequest(id)
      }
      void navigate({ to: '/sign-in', replace: true })
    } else if (!sessionLoading && session && pathname === '/') {
      const waiting = pendingOAuthRequest()
      if (waiting) {
        void navigate({ to: '/oauth/consent', search: { request: waiting }, replace: true })
      }
    } else if (!sessionLoading && session && pathname === '/sign-in') {
      void navigate({ to: '/', replace: true })
    }
  }, [
    setup.isPending,
    setup.data?.needsSetup,
    sessionLoading,
    session,
    pathname,
    searchStr,
    navigate,
    kitPending,
  ])

  if (!isPublicPath(pathname) && (setup.isPending || (!setup.data?.needsSetup && sessionLoading))) {
    return (
      <div className="flex h-full items-center justify-center text-sm text-[var(--db-text-muted)]">
        {t.loading}
      </div>
    )
  }

  return (
    <RealtimeProvider enabled={Boolean(session) && !session?.security.enrolmentRequired}>
      <Suspense
        fallback={
          <div className="flex h-full items-center justify-center text-sm text-[var(--db-text-muted)]">
            {t.loading}
          </div>
        }
      >
        {session && pathname !== '/setup' && !isPublicPath(pathname) ? (
          <EnrolmentGate required={Boolean(session.security.enrolmentRequired)}>
            <Outlet />
          </EnrolmentGate>
        ) : (
          <Outlet />
        )}
      </Suspense>
    </RealtimeProvider>
  )
}

const rootRoute = createRootRoute({
  component: RootComponent,
  notFoundComponent: NotFoundPage,
})

const setupRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/setup',
  component: SetupPage,
})

const signInRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/sign-in',
  component: SignInPage,
})

const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/',
  component: WorkspacePage,
})

// The address of a base is its overview: the tables with their views, and
// the trash. A table is one step further down, a view one more, so a deep
// link names exactly what it opens however many tables the base has.
const baseRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/bases/$baseId',
  // ?automation=<id> opens an automation, as a notification about it links.
  // ?tab=suggestions shows the suggestions of the base (M8-P20).
  validateSearch: (
    search: Record<string, unknown>,
  ): { automation?: string; tab?: 'health' | 'suggestions' } => ({
    tab: search.tab === 'suggestions' || search.tab === 'health' ? search.tab : undefined,
    automation:
      typeof search.automation === 'string' && /^[0-9a-f-]{36}$/i.test(search.automation)
        ? search.automation.toLowerCase()
        : undefined,
  }),
  component: function BaseRouteComponent() {
    const { baseId } = baseRoute.useParams()
    const { automation, tab } = baseRoute.useSearch()
    return <BaseOverviewPage baseId={baseId} automationId={automation} tab={tab} />
  },
})

const tableRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/bases/$baseId/tables/$tableId',
  validateSearch: validateViewSearch,
  component: function TableRouteComponent() {
    const { baseId, tableId } = tableRoute.useParams()
    const search = tableRoute.useSearch()
    return <BasePage baseId={baseId} tableId={tableId} viewSearch={search} />
  },
})

const viewRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/bases/$baseId/tables/$tableId/views/$viewId',
  validateSearch: validateViewSearch,
  component: function ViewRouteComponent() {
    const { baseId, tableId, viewId } = viewRoute.useParams()
    const search = viewRoute.useSearch()
    return <BasePage baseId={baseId} tableId={tableId} viewId={viewId} viewSearch={search} />
  },
})

// A page of a base. Its variables are in the address, as v.<name>.
const pageRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/bases/$baseId/pages/$pageId',
  validateSearch: validatePageSearch,
  component: function PageRouteComponent() {
    const { baseId, pageId } = pageRoute.useParams()
    const search = pageRoute.useSearch()
    return <PagePage key={pageId} baseId={baseId} pageId={pageId} search={search} />
  },
})

const publicFormRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/forms/$token',
  component: function PublicFormRoute() {
    return <PublicFormPage token={publicFormRoute.useParams().token} />
  },
})

const inviteRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/invite',
  component: InvitePage,
})

const unsubscribeRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/unsubscribe/$token',
  component: function UnsubscribeRoute() {
    return <UnsubscribePage token={unsubscribeRoute.useParams().token} />
  },
})

// Sign-up and password reset
const signUpRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/sign-up',
  component: SignUpPage,
})

const verifySignUpRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/verify-sign-up',
  component: VerifySignUpPage,
})

const resetPasswordRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/reset-password',
  component: ResetPasswordPage,
})

// /oauth/consent?request=<id>. The server always sends the browser here.
const oauthConsentRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/oauth/consent',
  validateSearch: (search: Record<string, unknown>): { request?: string } => ({
    request: validRequestId(search.request) ? search.request : undefined,
  }),
  component: function OAuthConsentRoute() {
    const { request } = oauthConsentRoute.useSearch()
    return <OAuthConsentPage requestId={request ?? ''} />
  },
})

// /admin opens the first section of the admin panel; /admin/$section opens one.
const adminRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/admin',
  component: function AdminRoute() {
    return <AdminPage />
  },
})

const adminSectionRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/admin/$section',
  component: function AdminSectionRoute() {
    return <AdminPage sectionId={adminSectionRoute.useParams().section} />
  },
})

const routeTree = rootRoute.addChildren([
  publicFormRoute,
  inviteRoute,
  unsubscribeRoute,
  setupRoute,
  signInRoute,
  indexRoute,
  baseRoute,
  tableRoute,
  viewRoute,
  pageRoute,
  // Sign-up and password reset
  signUpRoute,
  verifySignUpRoute,
  resetPasswordRoute,
  adminRoute,
  adminSectionRoute,
  oauthConsentRoute,
])

/**
 * Builds the router on the browser's history, or on the history a caller
 * brings, as a test does.
 */
export function createAppRouter(history?: RouterHistory) {
  return createRouter({
    routeTree,
    defaultPreload: 'intent',
    defaultNotFoundComponent: NotFoundPage,
    history,
  })
}

export const router = createAppRouter()

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}
