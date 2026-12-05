import { ShieldCheck } from 'lucide-react'
import { useEffect } from 'react'
import { EnrolSecondFactor } from '../components/EnrolSecondFactor'
import { useSignOut } from '../lib/api/queries'
import { useI18n } from '../lib/i18n'
import { buttonClass } from './admin/shared'

/**
 * Shown to an instance admin who has no second factor yet (M5-S11): the
 * server lets such a session do nothing else. onDone runs once a factor is
 * set up and its recovery codes are saved.
 */
export function EnrolmentPage({ onDone }: { onDone: () => void }) {
  const { t } = useI18n()
  const signOut = useSignOut()

  useEffect(() => {
    document.title = `${t.enrolTitle} | ${t.appName}`
  }, [t])

  return (
    <main className="flex min-h-full items-center justify-center bg-[var(--db-bg)] p-6">
      <div className="w-full max-w-xl rounded-2xl border border-[var(--db-border)] bg-[var(--db-surface)] p-7 shadow-sm">
        <div className="mb-5 flex items-center gap-3">
          <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-[var(--db-accent)] text-[var(--db-accent-text)]">
            <ShieldCheck aria-hidden="true" className="h-5 w-5" />
          </div>
          <div>
            <h1 className="text-xl font-semibold tracking-tight">{t.enrolTitle}</h1>
            <p className="text-sm text-[var(--db-text-muted)]">{t.enrolIntro}</p>
          </div>
        </div>
        <EnrolSecondFactor
          onDone={onDone}
          continueLabel={t.enrolContinue}
          waitingHint={t.setupFactorWaiting}
        />
        <div className="mt-6 border-t border-[var(--db-border-subtle)] pt-4">
          <button type="button" className={buttonClass} onClick={() => signOut.mutate()}>
            {t.signOut}
          </button>
        </div>
      </div>
    </main>
  )
}
