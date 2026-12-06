import { KeyRound, Link2, Unlink } from 'lucide-react'
import { useA11y } from '../lib/a11y'
import { describe as describeError } from '../lib/api/errors'
import { useIdentities, useLinkIdentity, useUnlinkIdentity } from '../lib/api/identities'
import { useSession } from '../lib/api/queries'
import { fill, useI18n } from '../lib/i18n'
import { ConnectedApps } from './ConnectedApps'
import { Modal } from './Modal'
import { useToast } from './Toast'
import { TwoFactorSection } from './TwoFactorSection'

/**
 * The signed-in person's account: who they are and the ways they can sign in.
 * A provider is linked by signing in there; the server refuses to unlink the
 * last way in, and the list says which ones that would be.
 */
export function AccountModal({
  open,
  onClose,
  error,
}: {
  open: boolean
  onClose: () => void
  /** A message to show first, such as why a link did not complete. */
  error?: string
}) {
  const { t } = useI18n()
  const { notify } = useToast()
  const { session } = useSession()
  const { screenReaderMode, setScreenReaderMode } = useA11y()
  const identities = useIdentities(open)
  const link = useLinkIdentity()
  const unlink = useUnlinkIdentity()

  const data = identities.data
  const problem = link.error ?? unlink.error ?? identities.error
  const available = data?.available ?? []

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t.account}
      closeLabel={t.close}
      maxWidthClass="max-w-lg"
    >
      <div className="mb-5">
        <p className="text-sm font-medium">{session?.user.name}</p>
        <p className="text-xs text-[var(--db-text-muted)]">{session?.user.email}</p>
      </div>

      <h3 className="text-sm font-semibold">{t.accountSignIn}</h3>
      <p className="mb-3 text-xs text-[var(--db-text-muted)]">{t.accountSignInHint}</p>

      {problem || error ? (
        <div
          role="alert"
          className="mb-3 rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
        >
          {problem ? describeError(problem) : error}
        </div>
      ) : null}

      <ul className="divide-y divide-[var(--db-border-subtle)] rounded-lg border border-[var(--db-border-subtle)]">
        <li className="flex items-center justify-between gap-3 px-3 py-2.5">
          <span className="inline-flex items-center gap-2 text-sm">
            <KeyRound aria-hidden="true" className="h-4 w-4 text-[var(--db-text-muted)]" />
            {t.accountPassword}
          </span>
          <span className="text-xs text-[var(--db-text-muted)]">
            {data?.hasPassword ? t.accountPasswordSet : t.accountPasswordNone}
          </span>
        </li>
        {(data?.identities ?? []).map((identity) => (
          <li key={identity.id} className="flex items-center justify-between gap-3 px-3 py-2.5">
            <div className="min-w-0">
              <p className="truncate text-sm font-medium">{identity.providerName}</p>
              <p className="truncate text-xs text-[var(--db-text-muted)]">
                {fill(t.accountLinkedAs, { email: identity.email })}
              </p>
            </div>
            {identity.unlinkable ? (
              <button
                type="button"
                disabled={unlink.isPending}
                onClick={() =>
                  unlink.mutate(identity.id, { onSuccess: () => notify(t.accountUnlinked, 'info') })
                }
                aria-label={fill(t.accountUnlink, { provider: identity.providerName })}
                title={fill(t.accountUnlink, { provider: identity.providerName })}
                className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-danger-soft)] hover:text-[var(--db-danger)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-danger)]"
              >
                <Unlink aria-hidden="true" className="h-3.5 w-3.5" />
              </button>
            ) : (
              <span className="max-w-40 text-right text-[11px] text-[var(--db-text-muted)]">
                {t.accountLastOnly}
              </span>
            )}
          </li>
        ))}
      </ul>

      {data && available.length === 0 ? (
        <p className="mt-3 text-xs text-[var(--db-text-muted)]">{t.accountNoProviders}</p>
      ) : null}
      {available.length > 0 ? (
        <div className="mt-4 flex flex-wrap gap-2">
          {available.map((provider) => (
            <button
              key={provider.id}
              type="button"
              disabled={link.isPending}
              onClick={() => link.mutate(provider.id)}
              className="inline-flex items-center gap-1.5 rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-1.5 text-xs font-medium transition-colors hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-60"
            >
              <Link2 aria-hidden="true" className="h-3.5 w-3.5" />
              {fill(t.accountLink, { provider: provider.name })}
            </button>
          ))}
        </div>
      ) : null}

      <h3 className="mt-6 text-sm font-semibold">{t.a11yHeading}</h3>
      <label className="mt-2 flex items-start gap-3 text-sm">
        <input
          type="checkbox"
          checked={screenReaderMode}
          onChange={(event) => setScreenReaderMode(event.target.checked)}
          className="size-6 shrink-0"
        />
        <span>
          <span className="font-medium">{t.a11yScreenReaderMode}</span>
          <span className="block text-xs text-[var(--db-text-muted)]">
            {t.a11yScreenReaderModeHint}
          </span>
        </span>
      </label>

      <ConnectedApps open={open} />

      <TwoFactorSection open={open} />
    </Modal>
  )
}
