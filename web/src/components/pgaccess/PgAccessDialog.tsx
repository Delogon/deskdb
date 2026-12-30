// The dialog of Postgres access, loaded when first opened. The panel is only
// mounted while it is open, so a password that is on the screen is gone once it
// closes; a click beside it does not close it, and Escape does not while the
// password shows.
import { useState } from 'react'
import { fill, useI18n } from '../../lib/i18n'
import { usePgText } from '../../locales/pgaccess'
import { Modal } from '../Modal'
import { PgAccessPanel } from './PgAccessPanel'

export function PgAccessDialog({
  open,
  onClose,
  baseId,
  baseName,
}: {
  open: boolean
  onClose: () => void
  baseId: string
  baseName: string
}) {
  const { t } = useI18n()
  const p = usePgText()
  const [secret, setSecret] = useState(false)
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={fill(p.title, { name: baseName })}
      closeLabel={t.close}
      maxWidthClass="max-w-2xl"
      lightDismiss={false}
      keepOnEscape={secret}
    >
      {open ? <PgAccessPanel baseId={baseId} onSecret={setSecret} /> : null}
    </Modal>
  )
}
