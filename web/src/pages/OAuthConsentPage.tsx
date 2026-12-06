import { Link2, ShieldQuestion } from 'lucide-react'
import { useEffect, useId, useRef, useState } from 'react'
import { ReauthPrompt } from '../components/ReauthPrompt'
import { describe as describeError, needsReauthentication } from '../lib/api/errors'
import type { TokenGrant } from '../lib/api/generated'
import {
  useApproveOAuthRequest,
  useBasesOfWorkspaces,
  useDenyOAuthRequest,
  useOAuthRequest,
} from '../lib/api/oauth'
import { useSession } from '../lib/api/queries'
import { fill, useI18n } from '../lib/i18n'
import {
  forgetOAuthRequest,
  hostCanLookAlike,
  identifyingHost,
  leaveFor,
  safeRedirect,
  vouchedHomePage,
} from '../lib/oauthRedirect'

type Capability = TokenGrant['capabilities'] extends Array<infer C> | null ? C : never
type Optional = Exclude<Capability, 'read' | 'manage'>

/** How long a connection lasts, and the one that is chosen first. */
const EXPIRY_DAYS = [7, 30, 90, 365] as const
export const DEFAULT_CONNECTION_DAYS = 30

const buttonClass =
  'rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-4 py-2 text-sm font-medium text-[var(--db-text)] transition hover:bg-[var(--db-surface-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'
const primaryClass =
  'rounded-lg bg-[var(--db-accent)] px-4 py-2 text-sm font-medium text-[var(--db-accent-text)] transition hover:opacity-95 disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]'

function Shell({ children }: { children: React.ReactNode }) {
  return (
    <main className="flex min-h-full items-center justify-center bg-[var(--db-bg)] p-6">
      <div className="w-full max-w-lg rounded-2xl border border-[var(--db-border)] bg-[var(--db-surface)] p-7 shadow-sm">
        {children}
      </div>
    </main>
  )
}

/** A plain page for a request that is gone, with the way back and nothing else. */
function Gone() {
  const { t } = useI18n()
  useEffect(() => {
    document.title = `${t.oauthGoneTitle} | ${t.appName}`
  }, [t])
  return (
    <Shell>
      <h1 className="text-xl font-semibold tracking-tight">{t.oauthGoneTitle}</h1>
      <p className="mt-2 text-sm text-[var(--db-text-muted)]">{t.oauthGoneBody}</p>
      <a href="/" className={`${primaryClass} mt-5 inline-block`}>
        {t.oauthOpenDeskDB}
      </a>
    </Shell>
  )
}

/** Whether this page is shown inside another page. */
function isFramed(): boolean {
  try {
    return window.top !== window.self
  } catch {
    return true
  }
}

/**
 * The page an AI app sends a person to. It says who asks and where the browser
 * will return to, offers the bases and what the app may do (read only and no
 * base to begin with), and acts only on a click of Approve or Deny.
 */
export function OAuthConsentPage({ requestId }: { requestId: string }) {
  const { t } = useI18n()
  if (isFramed()) {
    return (
      <Shell>
        <p role="alert" className="text-sm">
          {t.oauthFramed}
        </p>
      </Shell>
    )
  }
  if (!requestId) return <Gone />
  return <Consent requestId={requestId} />
}

function Consent({ requestId }: { requestId: string }) {
  const { t } = useI18n()
  const ids = useId()
  const { session } = useSession()
  const request = useOAuthRequest(requestId)
  const approve = useApproveOAuthRequest(requestId)
  const deny = useDenyOAuthRequest(requestId)
  const heading = useRef<HTMLHeadingElement>(null)

  const workspaces = session?.workspaces ?? []
  const lists = useBasesOfWorkspaces(workspaces.map((w) => w.id))
  const groups = workspaces.map((w, i) => ({
    workspace: w,
    bases: lists[i]?.data ?? [],
  }))
  const total = groups.reduce((n, g) => n + g.bases.length, 0)
  const loadingBases = lists.some((l) => l.isPending)

  const [chosen, setChosen] = useState<string[] | null>(null)
  const [caps, setCaps] = useState<Optional[]>([])
  const [days, setDays] = useState<number>(DEFAULT_CONNECTION_DAYS)
  const [problem, setProblem] = useState<string | null>(null)
  // Approving hands out access, so it needs a recent sign-in, as making a
  // token does: the server answers with the reauthentication problem.
  const [confirming, setConfirming] = useState(false)
  const [leaving, setLeaving] = useState(false)

  // No base is chosen, unless the person has exactly one.
  const selected = chosen ?? (total === 1 ? groups.flatMap((g) => g.bases.map((b) => b.id)) : [])

  useEffect(() => {
    document.title = `${t.oauthPageTitle} | ${t.appName}`
  }, [t])
  useEffect(() => {
    // The request has been opened: a sign-in no longer needs to remember it.
    forgetOAuthRequest()
  }, [])
  const ready = Boolean(request.data)
  useEffect(() => {
    if (ready) heading.current?.focus()
  }, [ready])

  if (request.isPending) {
    return (
      <Shell>
        <p role="status" className="text-sm text-[var(--db-text-muted)]">
          {t.loading}
        </p>
      </Shell>
    )
  }
  if (request.error || !request.data) return <Gone />

  const { client } = request.data
  // For a metadata client, the host of its document is the one checked fact:
  // it is shown next to the name. A client that registered itself has only a
  // name it chose, so the heading says so.
  const vouchedBy = identifyingHost(client)
  const homePage = vouchedHomePage(client)
  const asked = request.data.requestedCapabilities ?? []
  const mayPersonal = (workspace: { personalData?: boolean }) => Boolean(workspace.personalData)
  // Personal data is offered only if the app asked for it and the person may see it.
  const offerPersonal =
    asked.includes('personal') && groups.some((g) => mayPersonal(g.workspace) && g.bases.length > 0)
  const offerMore = (['schema', 'delete'] as const).filter((c) => asked.includes(c))
  const hasMore = offerMore.length > 0 || offerPersonal

  const toggleBase = (id: string) =>
    setChosen(selected.includes(id) ? selected.filter((b) => b !== id) : [...selected, id])
  const toggleCap = (cap: Optional) =>
    setCaps(caps.includes(cap) ? caps.filter((c) => c !== cap) : [...caps, cap])

  const follow = (redirectTo: string) => {
    const target = safeRedirect(redirectTo)
    if (!target) {
      setProblem(t.oauthGoneBody)
      return
    }
    setLeaving(true)
    leaveFor(target)
  }

  const onApprove = () => {
    if (selected.length === 0) {
      setProblem(t.oauthNeedsBase)
      return
    }
    setProblem(null)
    const grants: TokenGrant[] = []
    for (const g of groups) {
      const baseIds = g.bases.map((b) => b.id).filter((id) => selected.includes(id))
      if (baseIds.length === 0) continue
      const capabilities: Capability[] = ['read']
      if (caps.includes('records') && asked.includes('records')) capabilities.push('records')
      for (const c of offerMore) if (caps.includes(c)) capabilities.push(c)
      if (caps.includes('personal') && offerPersonal && mayPersonal(g.workspace)) {
        capabilities.push('personal')
      }
      grants.push({ workspaceId: g.workspace.id, baseIds, capabilities })
    }
    approve.mutate(
      { grants, expiresInDays: days },
      {
        onSuccess: (d) => follow(d.redirectTo),
        onError: (e) => {
          if (needsReauthentication(e)) {
            setConfirming(true)
            return
          }
          setProblem(describeError(e))
        },
      },
    )
  }
  const onDeny = () => {
    setProblem(null)
    deny.mutate(undefined, {
      onSuccess: (d) => follow(d.redirectTo),
      onError: (e) => setProblem(describeError(e)),
    })
  }

  const busy = approve.isPending || deny.isPending || leaving || confirming
  const capBox = (cap: Optional, label: string) => (
    <label className="flex items-center gap-2 text-sm">
      <input type="checkbox" checked={caps.includes(cap)} onChange={() => toggleCap(cap)} />
      {label}
    </label>
  )

  return (
    <Shell>
      <div className="mb-5 flex items-start gap-3">
        <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-[var(--db-accent)] text-[var(--db-accent-text)]">
          <Link2 aria-hidden="true" className="h-5 w-5" />
        </div>
        <div className="min-w-0">
          <h1
            ref={heading}
            tabIndex={-1}
            className="break-words text-xl font-semibold tracking-tight outline-none"
          >
            {vouchedBy
              ? fill(t.oauthWho, { name: client.name })
              : fill(t.oauthWhoDynamic, { name: client.name })}
          </h1>
          {vouchedBy ? (
            <p data-testid="identified-by" className="break-all text-sm font-semibold">
              {fill(t.oauthIdentifiedBy, { host: vouchedBy })}
            </p>
          ) : (
            <p data-testid="identified-by" className="text-sm font-semibold">
              {t.oauthSelfRegistered}
            </p>
          )}
          {vouchedBy && hostCanLookAlike(vouchedBy) ? (
            <p role="note" className="text-xs text-[var(--db-danger)]">
              {t.oauthLookalike}
            </p>
          ) : null}
          {session ? (
            <p className="text-xs text-[var(--db-text-muted)]">
              {fill(t.oauthSignedInAs, { email: session.user.email })}
            </p>
          ) : null}
        </div>
      </div>

      <dl className="mb-4 space-y-2 rounded-lg border border-[var(--db-border-subtle)] p-3 text-sm">
        <div>
          <dt className="text-xs text-[var(--db-text-muted)]">{t.oauthAppName}</dt>
          <dd className="break-words font-medium">{client.name}</dd>
        </div>
        {homePage ? (
          <div>
            <dt className="text-xs text-[var(--db-text-muted)]">{t.oauthAppHome}</dt>
            <dd className="break-all">{homePage}</dd>
          </div>
        ) : null}
        <div>
          <dt className="text-xs text-[var(--db-text-muted)]">{t.oauthRedirectLabel}</dt>
          <dd data-testid="redirect-host" className="break-all font-mono font-semibold">
            {client.redirectHost}
          </dd>
          <dd className="text-xs text-[var(--db-text-muted)]">{t.oauthRedirectHint}</dd>
          {hostCanLookAlike(client.redirectHost) ? (
            <dd role="note" className="mt-1 text-xs text-[var(--db-danger)]">
              {t.oauthLookalike}
            </dd>
          ) : null}
        </div>
      </dl>
      <p className="mb-5 flex items-start gap-2 text-xs text-[var(--db-text-muted)]">
        <ShieldQuestion aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0" />
        {vouchedBy ? fill(t.oauthRegMetadata, { host: vouchedBy }) : t.oauthRegDynamic}
      </p>

      <fieldset className="mb-5">
        <legend className="mb-1 text-sm font-semibold">{t.oauthBasesLegend}</legend>
        <p className="mb-2 text-xs text-[var(--db-text-muted)]">{t.oauthBasesHint}</p>
        {!loadingBases && total === 0 ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.oauthNoBases}</p>
        ) : null}
        {groups
          .filter((g) => g.bases.length > 0)
          .map((g) => (
            <div key={g.workspace.id} className="mb-2">
              {groups.length > 1 ? (
                <p className="text-xs font-medium text-[var(--db-text-muted)]">
                  {g.workspace.name}
                </p>
              ) : null}
              <ul className="grid gap-1 sm:grid-cols-2">
                {g.bases.map((b) => (
                  <li key={b.id}>
                    <label className="flex items-center gap-2 text-sm">
                      <input
                        type="checkbox"
                        checked={selected.includes(b.id)}
                        onChange={() => toggleBase(b.id)}
                      />
                      <span className="break-words">{b.name}</span>
                    </label>
                  </li>
                ))}
              </ul>
            </div>
          ))}
      </fieldset>

      <fieldset className="mb-5 space-y-1">
        <legend className="mb-1 text-sm font-semibold">{t.oauthCapsLegend}</legend>
        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked disabled readOnly />
          {t.apiTokenCapRead}
        </label>
        {asked.includes('records') ? capBox('records', t.apiTokenCapRecords) : null}
        {hasMore ? (
          <details>
            <summary className="cursor-pointer text-xs text-[var(--db-text-muted)]">
              {t.apiTokenMore}
            </summary>
            <div className="mt-1 space-y-1">
              {offerMore.includes('schema') ? capBox('schema', t.apiTokenCapSchema) : null}
              {offerMore.includes('delete') ? capBox('delete', t.apiTokenCapDelete) : null}
              {offerPersonal ? (
                <div>
                  {capBox('personal', t.apiTokenCapPersonal)}
                  <p className="text-xs text-[var(--db-text-muted)]">{t.oauthPersonalHint}</p>
                </div>
              ) : null}
            </div>
          </details>
        ) : null}
      </fieldset>

      <div className="mb-5">
        <label htmlFor={`${ids}-days`} className="mb-1 block text-sm font-semibold">
          {t.oauthExpiry}
        </label>
        <select
          id={`${ids}-days`}
          value={days}
          onChange={(e) => setDays(Number(e.target.value))}
          className="rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-1.5 text-sm"
        >
          {EXPIRY_DAYS.map((d) => (
            <option key={d} value={d}>
              {d === 365 ? t.apiTokenYear : fill(t.apiTokenDays, { n: d })}
            </option>
          ))}
        </select>
        <p className="mt-1 text-xs text-[var(--db-text-muted)]">{t.oauthExpiryHint}</p>
      </div>

      {problem ? (
        <p role="alert" className="mb-3 text-sm text-[var(--db-danger)]">
          {problem}
        </p>
      ) : null}
      {confirming ? (
        <div className="mb-3">
          <ReauthPrompt
            onDone={() => {
              setConfirming(false)
              onApprove()
            }}
            onCancel={() => setConfirming(false)}
          />
        </div>
      ) : null}
      {leaving ? (
        <p role="status" className="mb-3 text-sm text-[var(--db-text-muted)]">
          {t.oauthReturning}
        </p>
      ) : null}

      <div className="flex justify-end gap-2">
        <button type="button" disabled={busy} onClick={onDeny} className={buttonClass}>
          {t.oauthDeny}
        </button>
        <button type="button" disabled={busy} onClick={onApprove} className={primaryClass}>
          {t.oauthApprove}
        </button>
      </div>
    </Shell>
  )
}
