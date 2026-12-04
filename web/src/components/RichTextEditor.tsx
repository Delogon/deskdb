import { type Editor, EditorContent, useEditor, useEditorState } from '@tiptap/react'
import StarterKit from '@tiptap/starter-kit'
import { Bold, Code, Heading2, Italic, List, ListOrdered, Quote, Strikethrough } from 'lucide-react'
import { type ComponentType, useCallback, useEffect, useRef } from 'react'
import { type Messages, useI18n } from '../lib/i18n'

export interface RichTextEditorProps {
  value: string
  onCommit: (value: string | null) => void
  onCancel: () => void
  ariaLabel?: string
  saveLabel?: string
  cancelLabel?: string
}

type ToolbarActionKey =
  | 'bold'
  | 'italic'
  | 'strike'
  | 'code'
  | 'heading2'
  | 'bulletList'
  | 'orderedList'
  | 'blockquote'

interface ToolbarItem {
  key: ToolbarActionKey
  labelKey: keyof Messages
  icon: ComponentType<{ className?: string; 'aria-hidden'?: boolean }>
  run: (editor: Editor) => void
}

const TOOLBAR_ITEMS: readonly ToolbarItem[] = [
  {
    key: 'bold',
    labelKey: 'rtBold',
    icon: Bold,
    run: (editor) => editor.chain().focus().toggleBold().run(),
  },
  {
    key: 'italic',
    labelKey: 'rtItalic',
    icon: Italic,
    run: (editor) => editor.chain().focus().toggleItalic().run(),
  },
  {
    key: 'strike',
    labelKey: 'rtStrike',
    icon: Strikethrough,
    run: (editor) => editor.chain().focus().toggleStrike().run(),
  },
  {
    key: 'code',
    labelKey: 'rtCode',
    icon: Code,
    run: (editor) => editor.chain().focus().toggleCode().run(),
  },
  {
    key: 'heading2',
    labelKey: 'rtHeading2',
    icon: Heading2,
    run: (editor) => editor.chain().focus().toggleHeading({ level: 2 }).run(),
  },
  {
    key: 'bulletList',
    labelKey: 'rtBulletList',
    icon: List,
    run: (editor) => editor.chain().focus().toggleBulletList().run(),
  },
  {
    key: 'orderedList',
    labelKey: 'rtOrderedList',
    icon: ListOrdered,
    run: (editor) => editor.chain().focus().toggleOrderedList().run(),
  },
  {
    key: 'blockquote',
    labelKey: 'rtQuote',
    icon: Quote,
    run: (editor) => editor.chain().focus().toggleBlockquote().run(),
  },
]

const EMPTY_ACTIVE_STATE: Record<ToolbarActionKey, boolean> = {
  bold: false,
  italic: false,
  strike: false,
  code: false,
  heading2: false,
  bulletList: false,
  orderedList: false,
  blockquote: false,
}

/**
 * Compact Tiptap v3 rich-text editor with accessible formatting toolbar,
 * keyboard shortcuts (`Escape` to cancel, `Cmd/Ctrl+Enter` to commit), and
 * `--db-*` design-token styling.
 */
export function RichTextEditor({
  value,
  onCommit,
  onCancel,
  ariaLabel,
  saveLabel,
  cancelLabel,
}: RichTextEditorProps) {
  const { t } = useI18n()
  const onCommitRef = useRef(onCommit)
  const onCancelRef = useRef(onCancel)
  onCommitRef.current = onCommit
  onCancelRef.current = onCancel

  const editorRef = useRef<Editor | null>(null)

  const commitCurrent = useCallback(() => {
    const current = editorRef.current
    if (!current) return
    onCommitRef.current(current.isEmpty ? null : current.getHTML())
  }, [])

  const editor = useEditor({
    extensions: [
      StarterKit.configure({
        heading: { levels: [1, 2, 3] },
        link: {
          openOnClick: false,
          autolink: true,
          HTMLAttributes: {
            rel: 'noopener noreferrer',
            target: '_blank',
          },
        },
      }),
    ],
    content: value,
    autofocus: 'end',
    editorProps: {
      attributes: {
        role: 'textbox',
        'aria-multiline': 'true',
        'aria-label': ariaLabel ?? t.rtEditorLabel,
        class: 'outline-none',
      },
      handleKeyDown: (_view, event) => {
        if (event.key === 'Escape') {
          event.preventDefault()
          event.stopPropagation()
          onCancelRef.current()
          return true
        }
        if ((event.metaKey || event.ctrlKey) && event.key === 'Enter') {
          event.preventDefault()
          event.stopPropagation()
          commitCurrent()
          return true
        }
        return false
      },
    },
  })

  editorRef.current = editor

  const containerRef = useRef<HTMLDivElement>(null)
  const prevValueRef = useRef(value)
  useEffect(() => {
    if (!editor || value === prevValueRef.current) return
    prevValueRef.current = value
    if (editor.getHTML() !== value) {
      editor.commands.setContent(value || '', { emitUpdate: false })
    }
  }, [editor, value])

  useEffect(() => {
    const container = containerRef.current
    if (!container) return
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        e.stopPropagation()
        onCancelRef.current()
      } else if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
        e.preventDefault()
        e.stopPropagation()
        commitCurrent()
      }
    }
    container.addEventListener('keydown', handleKeyDown)
    return () => container.removeEventListener('keydown', handleKeyDown)
  }, [commitCurrent])

  const activeState =
    useEditorState({
      editor,
      selector: ({ editor: e }) => {
        if (!e) return EMPTY_ACTIVE_STATE
        return {
          bold: e.isActive('bold'),
          italic: e.isActive('italic'),
          strike: e.isActive('strike'),
          code: e.isActive('code'),
          heading2: e.isActive('heading', { level: 2 }),
          bulletList: e.isActive('bulletList'),
          orderedList: e.isActive('orderedList'),
          blockquote: e.isActive('blockquote'),
        }
      },
    }) ?? EMPTY_ACTIVE_STATE

  return (
    <div
      ref={containerRef}
      className="flex flex-col overflow-hidden rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-elevated)] text-[var(--db-text)] shadow-lg"
    >
      <div
        role="toolbar"
        aria-label={t.toolbarFormatting}
        className="flex flex-wrap items-center gap-0.5 border-b border-[var(--db-border-subtle)] bg-[var(--db-surface-subtle)] px-2 py-1.5"
      >
        {TOOLBAR_ITEMS.map(({ key, labelKey, icon: Icon, run }) => {
          const isActive = activeState[key]
          return (
            <button
              key={key}
              type="button"
              aria-label={t[labelKey]}
              aria-pressed={isActive}
              disabled={!editor}
              onClick={() => {
                if (editor) run(editor)
              }}
              className={`inline-flex h-7 w-7 items-center justify-center rounded-md transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-50 ${
                isActive
                  ? 'bg-[var(--db-accent-soft)] text-[var(--db-accent)]'
                  : 'text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)]'
              }`}
            >
              <Icon aria-hidden={true} className="h-3.5 w-3.5" />
            </button>
          )
        })}
      </div>

      <EditorContent
        editor={editor}
        className="max-h-72 min-h-32 overflow-y-auto bg-[var(--db-surface)] px-3 py-2.5 text-sm leading-relaxed text-[var(--db-text)] [&_.ProseMirror]:min-h-24 [&_.ProseMirror]:outline-none [&_.ProseMirror_a]:text-[var(--db-accent)] [&_.ProseMirror_a]:underline [&_.ProseMirror_a]:underline-offset-2 [&_.ProseMirror_blockquote]:my-2 [&_.ProseMirror_blockquote]:border-l-2 [&_.ProseMirror_blockquote]:border-[var(--db-border)] [&_.ProseMirror_blockquote]:pl-3 [&_.ProseMirror_blockquote]:italic [&_.ProseMirror_blockquote]:text-[var(--db-text-muted)] [&_.ProseMirror_code]:rounded [&_.ProseMirror_code]:bg-[var(--db-surface-muted)] [&_.ProseMirror_code]:px-1 [&_.ProseMirror_code]:py-0.5 [&_.ProseMirror_code]:font-mono [&_.ProseMirror_code]:text-[0.85em] [&_.ProseMirror_h1]:my-1.5 [&_.ProseMirror_h1]:text-lg [&_.ProseMirror_h1]:font-semibold [&_.ProseMirror_h2]:my-1.5 [&_.ProseMirror_h2]:text-base [&_.ProseMirror_h2]:font-semibold [&_.ProseMirror_h3]:my-1 [&_.ProseMirror_h3]:text-sm [&_.ProseMirror_h3]:font-semibold [&_.ProseMirror_hr]:my-2 [&_.ProseMirror_hr]:border-[var(--db-border-subtle)] [&_.ProseMirror_li]:my-0.5 [&_.ProseMirror_ol]:my-1.5 [&_.ProseMirror_ol]:list-decimal [&_.ProseMirror_ol]:pl-5 [&_.ProseMirror_p]:my-1 [&_.ProseMirror_pre]:my-2 [&_.ProseMirror_pre]:overflow-x-auto [&_.ProseMirror_pre]:rounded-lg [&_.ProseMirror_pre]:bg-[var(--db-surface-subtle)] [&_.ProseMirror_pre]:p-2.5 [&_.ProseMirror_pre]:font-mono [&_.ProseMirror_pre]:text-xs [&_.ProseMirror_pre_code]:bg-transparent [&_.ProseMirror_pre_code]:p-0 [&_.ProseMirror_ul]:my-1.5 [&_.ProseMirror_ul]:list-disc [&_.ProseMirror_ul]:pl-5"
      />

      <div className="flex items-center justify-end gap-2 border-t border-[var(--db-border-subtle)] bg-[var(--db-surface-subtle)] px-3 py-2">
        <button
          type="button"
          onClick={() => onCancelRef.current()}
          className="inline-flex min-h-7 items-center gap-1.5 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1 text-xs font-medium text-[var(--db-text)] transition-colors hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
        >
          <span>{cancelLabel ?? t.cancel}</span>
          <kbd className="rounded bg-[var(--db-surface-muted)] px-1 py-0.5 font-sans text-[10px] font-medium text-[var(--db-text-muted)]">
            Esc
          </kbd>
        </button>
        <button
          type="button"
          onClick={commitCurrent}
          className="inline-flex min-h-7 items-center gap-1.5 rounded-md bg-[var(--db-accent)] px-2.5 py-1 text-xs font-medium text-[var(--db-accent-text)] transition-colors hover:bg-[var(--db-accent-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
        >
          <span>{saveLabel ?? t.save}</span>
          <kbd className="rounded bg-black/15 px-1 py-0.5 font-sans text-[10px] font-medium">
            ⌘↵
          </kbd>
        </button>
      </div>
    </div>
  )
}
