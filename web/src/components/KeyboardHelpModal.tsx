import { useI18n } from '../lib/i18n'
import { Modal } from './Modal'

/** One row of the shortcut table: the keys are the same in every language. */
const SHORTCUTS: readonly { keys: readonly string[]; label: string }[] = [
  { keys: ['↑ ↓ ← →'], label: 'a11yKeyMove' },
  { keys: ['Shift + ↑ ↓ ← →'], label: 'a11yKeyExtend' },
  { keys: ['Tab', 'Shift + Tab'], label: 'a11yKeyTab' },
  { keys: ['Home', 'End'], label: 'a11yKeyEdges' },
  { keys: ['Ctrl + Home', 'Ctrl + End'], label: 'a11yKeyCorners' },
  { keys: ['Page Up', 'Page Down'], label: 'a11yKeyPage' },
  { keys: ['Enter', 'F2'], label: 'a11yKeyEdit' },
  { keys: ['A–Z, 0–9'], label: 'a11yKeyType' },
  { keys: ['Esc'], label: 'a11yKeyEscape' },
  { keys: ['Space'], label: 'a11yKeySpace' },
  { keys: ['Shift + Enter'], label: 'a11yKeyAddRecord' },
  { keys: ['Delete', 'Backspace'], label: 'a11yKeyClear' },
  { keys: ['Ctrl + C', 'Ctrl + X', 'Ctrl + V'], label: 'a11yKeyClipboard' },
  { keys: ['Ctrl + D', 'Ctrl + R'], label: 'a11yKeyFill' },
  { keys: ['Alt + Shift + ← →'], label: 'a11yKeyMoveColumn' },
  { keys: ['← →'], label: 'a11yKeyResize' },
  { keys: ['Ctrl + F'], label: 'a11yKeyFind' },
  { keys: ['Ctrl + Z', 'Ctrl + Shift + Z'], label: 'a11yKeyUndo' },
  { keys: ['F1', 'Ctrl + /'], label: 'a11yKeyHelp' },
] as const

/** The keyboard shortcuts of the grid (WCAG 2.1.1, 3.3.5 help), opened with F1 or Ctrl+/. */
export function KeyboardHelpModal({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { t } = useI18n()
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t.a11yKeyboardHelp}
      closeLabel={t.close}
      maxWidthClass="max-w-2xl"
    >
      <p className="mb-3 text-sm text-[var(--db-text-muted)]">{t.a11yKeyboardHelpIntro}</p>
      <table className="w-full border-collapse text-left text-sm">
        <thead>
          <tr className="border-b border-[var(--db-border)]">
            <th scope="col" className="w-2/5 py-2 pr-3 font-semibold">
              {t.a11yKeysColumn}
            </th>
            <th scope="col" className="py-2 font-semibold">
              {t.a11yActionColumn}
            </th>
          </tr>
        </thead>
        <tbody>
          {SHORTCUTS.map(({ keys, label }) => (
            <tr key={label} className="border-b border-[var(--db-border-subtle)] align-top">
              <th scope="row" className="py-2 pr-3 font-normal">
                <span className="flex flex-wrap gap-1.5">
                  {keys.map((key) => (
                    <kbd
                      key={key}
                      className="rounded border border-[var(--db-control-border)] bg-[var(--db-surface-subtle)] px-1.5 py-0.5 font-sans text-xs"
                    >
                      {key}
                    </kbd>
                  ))}
                </span>
              </th>
              <td className="py-2">{t[label as keyof typeof t]}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </Modal>
  )
}
