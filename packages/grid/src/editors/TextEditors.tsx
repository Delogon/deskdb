import {
  type HTMLAttributes,
  type HTMLInputTypeAttribute,
  useEffect,
  useRef,
  useState,
} from 'react'
import { ownNumberPaste, parseClipboardCell } from '../clipboard.ts'
import { displayNumberText } from '../format.ts'
import { inputNumberText } from '../numbers.ts'
import { useEditorSession } from '../popover.tsx'
import type { CellEditContext } from '../types.ts'

export function TextEditor({
  value,
  initialInput,
  commit,
  cancel,
  inputType = 'text',
  inputMode,
}: CellEditContext & {
  inputType?: HTMLInputTypeAttribute
  inputMode?: HTMLAttributes<HTMLInputElement>['inputMode']
}) {
  const [draft, setDraft] = useState(() =>
    initialInput !== undefined ? initialInput : value == null ? '' : String(value),
  )
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    const el = inputRef.current
    if (!el) return
    el.focus()
    if (initialInput !== undefined) {
      el.setSelectionRange(el.value.length, el.value.length)
    } else {
      el.select()
    }
  }, [initialInput])

  return (
    <input
      ref={inputRef}
      type={inputType}
      inputMode={inputMode}
      value={draft}
      aria-label="Edit cell value"
      onChange={(e) => setDraft(e.target.value)}
      onBlur={() => commit(draft === '' ? null : draft, 'none')}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.preventDefault()
          e.stopPropagation()
          cancel()
        } else if (e.key === 'Enter') {
          e.preventDefault()
          e.stopPropagation()
          commit(draft === '' ? null : draft, 'down')
        } else if (e.key === 'Tab') {
          e.preventDefault()
          e.stopPropagation()
          commit(draft === '' ? null : draft, e.shiftKey ? 'left' : 'right')
        }
      }}
      className="h-full w-full bg-transparent px-2 text-sm text-[var(--db-text)] outline-none"
    />
  )
}

export function LongTextEditor({ value, initialInput, column, commit, cancel }: CellEditContext) {
  const [draft, setDraft] = useState(() =>
    initialInput !== undefined ? initialInput : value == null ? '' : String(value),
  )
  const textareaRef = useRef<HTMLTextAreaElement>(null)
  const session = useEditorSession(commit, cancel)

  useEffect(() => {
    const el = textareaRef.current
    if (!el) return
    el.focus()
    if (initialInput !== undefined) {
      el.setSelectionRange(el.value.length, el.value.length)
    } else {
      el.select()
    }
  }, [initialInput])

  return (
    <textarea
      ref={textareaRef}
      rows={4}
      value={draft}
      aria-label={`Edit ${column.name}`}
      onChange={(e) => setDraft(e.target.value)}
      onBlur={() => session.commit(draft === '' ? null : draft, 'none')}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.preventDefault()
          e.stopPropagation()
          session.cancel()
        } else if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
          e.preventDefault()
          e.stopPropagation()
          session.commit(draft === '' ? null : draft, 'none')
        } else if (e.key === 'Enter') {
          e.stopPropagation()
        } else if (e.key === 'Tab') {
          e.preventDefault()
          e.stopPropagation()
          session.commit(draft === '' ? null : draft, e.shiftKey ? 'left' : 'right')
        }
      }}
      className="absolute left-0 top-0 z-30 min-w-[260px] w-full resize-y overflow-auto rounded-md border border-[var(--db-accent)] bg-[var(--db-surface-elevated)] p-2 text-sm text-[var(--db-text)] shadow-lg outline-none"
    />
  )
}

export function NumberEditor({ value, initialInput, column, commit, cancel }: CellEditContext) {
  const [draft, setDraft] = useState(() =>
    initialInput !== undefined ? initialInput : inputNumberText(displayNumberText(value)),
  )
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    const el = inputRef.current
    if (!el) return
    el.focus()
    if (initialInput !== undefined) {
      el.setSelectionRange(el.value.length, el.value.length)
    } else {
      el.select()
    }
  }, [initialInput])

  // Text that is no number goes to the server, which says what is wrong.
  const parseDraft = (raw: string): unknown => {
    const trimmed = raw.trim()
    if (trimmed === '') return null
    try {
      return parseClipboardCell(trimmed, column)
    } catch {
      return trimmed
    }
  }

  return (
    <input
      ref={inputRef}
      type="text"
      inputMode="decimal"
      value={draft}
      aria-label="Edit number value"
      onChange={(e) => setDraft(e.target.value)}
      onPaste={(e) => {
        const next = ownNumberPaste(e)
        if (next === null) return
        e.preventDefault()
        setDraft(next)
      }}
      onBlur={() => commit(parseDraft(draft), 'none')}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.preventDefault()
          e.stopPropagation()
          cancel()
        } else if (e.key === 'Enter') {
          e.preventDefault()
          e.stopPropagation()
          commit(parseDraft(draft), 'down')
        } else if (e.key === 'Tab') {
          e.preventDefault()
          e.stopPropagation()
          commit(parseDraft(draft), e.shiftKey ? 'left' : 'right')
        }
      }}
      className="h-full w-full bg-transparent px-2 text-right font-mono text-sm tabular-nums text-[var(--db-text)] outline-none"
    />
  )
}
