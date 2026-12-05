import { useState } from 'react'
import { primaryButtonClass } from '../pages/admin/shared'
import { TwoFactorSection } from './TwoFactorSection'

/**
 * The enrolment of a second factor an instance admin must complete (M5-S11):
 * the authenticator app, passkeys and recovery codes, and a button that moves
 * on once a factor exists and its recovery codes were saved.
 */
export function EnrolSecondFactor({
  onDone,
  continueLabel,
  waitingHint,
}: {
  onDone: () => void
  continueLabel: string
  waitingHint: string
}) {
  const [ready, setReady] = useState(false)
  return (
    <div>
      <TwoFactorSection open onReady={setReady} />
      <div className="mt-5">
        <button type="button" disabled={!ready} onClick={onDone} className={primaryButtonClass}>
          {continueLabel}
        </button>
        {ready ? null : <p className="mt-2 text-xs text-[var(--db-text-muted)]">{waitingHint}</p>}
      </div>
    </div>
  )
}
