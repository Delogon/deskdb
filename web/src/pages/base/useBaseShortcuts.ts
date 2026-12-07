import { useEffect } from 'react'

function isEditableElement(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false
  const tag = target.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true
  if (target.isContentEditable) return true
  if (target.closest('dialog[open]')) return true
  return false
}

/**
 * Undo and redo (Ctrl/Cmd+Z, with Shift), and Shift+Enter for a new record,
 * anywhere on the page but in a field that takes text or under a dialog.
 */
export function useBaseShortcuts({
  blocked,
  history,
  onHistory,
  onAddRecord,
}: {
  /** A dialog of the page is open. */
  blocked: boolean
  history: { saving: boolean; canUndo: boolean; canRedo: boolean }
  onHistory: (redo: boolean) => void
  onAddRecord: () => void
}) {
  // Runs after every render so it always sees the latest handlers.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.defaultPrevented || blocked || isEditableElement(e.target)) return
      if (e.key.toLowerCase() === 'z' && (e.metaKey || e.ctrlKey) && !e.altKey) {
        if (!history.saving && !(e.shiftKey ? history.canRedo : history.canUndo)) return
        e.preventDefault()
        onHistory(e.shiftKey)
      } else if (e.key === 'Enter' && e.shiftKey && !e.metaKey && !e.ctrlKey && !e.altKey) {
        // Grid cells have already handled Shift+Enter.
        e.preventDefault()
        onAddRecord()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  })
}
