import {
  type Editor,
  EditorContent,
  mergeAttributes,
  Node,
  useEditor,
  useEditorState,
} from '@tiptap/react'
import StarterKit from '@tiptap/starter-kit'
import { Bold, Code, Italic, List, ListOrdered, Paperclip, Quote, X } from 'lucide-react'
import { type ComponentType, useEffect, useId, useRef, useState } from 'react'
import { type MentionableMember, useMentionable } from '../lib/api/comments'
import { type Messages, useI18n } from '../lib/i18n'
import { useDebouncedValue } from '../lib/useDebouncedValue'

/**
 * A mention of a member: `<span data-type="mention" data-id="…">@Name</span>`,
 * the form the server keeps and checks.
 */
export const Mention = Node.create({
  name: 'mention',
  group: 'inline',
  inline: true,
  atom: true,
  selectable: false,
  addAttributes() {
    return {
      id: {
        default: null,
        parseHTML: (element: HTMLElement) => element.getAttribute('data-id'),
        renderHTML: (attributes: { id?: string | null }) =>
          attributes.id ? { 'data-id': attributes.id } : {},
      },
      label: {
        default: '',
        parseHTML: (element: HTMLElement) => (element.textContent ?? '').replace(/^@/, ''),
        renderHTML: () => ({}),
      },
    }
  },
  parseHTML() {
    return [{ tag: 'span[data-type="mention"]' }]
  },
  renderHTML({ node, HTMLAttributes }) {
    return [
      'span',
      mergeAttributes({ 'data-type': 'mention' }, HTMLAttributes),
      `@${node.attrs.label}`,
    ]
  },
  renderText({ node }) {
    return `@${node.attrs.label}`
  },
})

/** What is being typed after an @, and where. */
export interface MentionQuery {
  query: string
  from: number
  to: number
}

/** Finds an @mention being typed just before the cursor. */
export function mentionQueryAt(textBefore: string, cursor: number): MentionQuery | null {
  const match = /(?:^|\s)@([^\s@]{0,30})$/.exec(textBefore)
  if (!match) return null
  const query = match[1] ?? ''
  return { query, from: cursor - query.length - 1, to: cursor }
}

function currentMention(editor: Editor): MentionQuery | null {
  const { selection } = editor.state
  if (!selection.empty) return null
  const { $from } = selection
  const textBefore = $from.parent.textBetween(
    Math.max(0, $from.parentOffset - 40),
    $from.parentOffset,
    undefined,
    '￼',
  )
  return mentionQueryAt(textBefore, $from.pos)
}

type Mark = 'bold' | 'italic' | 'code' | 'bulletList' | 'orderedList' | 'blockquote'

const TOOLBAR: readonly {
  key: Mark
  labelKey: keyof Messages
  icon: ComponentType<{ className?: string; 'aria-hidden'?: boolean }>
  run: (editor: Editor) => void
}[] = [
  { key: 'bold', labelKey: 'rtBold', icon: Bold, run: (e) => e.chain().focus().toggleBold().run() },
  {
    key: 'italic',
    labelKey: 'rtItalic',
    icon: Italic,
    run: (e) => e.chain().focus().toggleItalic().run(),
  },
  {
    key: 'code',
    labelKey: 'rtCode',
    icon: Code,
    run: (e) => e.chain().focus().toggleCode().run(),
  },
  {
    key: 'bulletList',
    labelKey: 'rtBulletList',
    icon: List,
    run: (e) => e.chain().focus().toggleBulletList().run(),
  },
  {
    key: 'orderedList',
    labelKey: 'rtOrderedList',
    icon: ListOrdered,
    run: (e) => e.chain().focus().toggleOrderedList().run(),
  },
  {
    key: 'blockquote',
    labelKey: 'rtQuote',
    icon: Quote,
    run: (e) => e.chain().focus().toggleBlockquote().run(),
  },
]

const NO_MARKS: Record<Mark, boolean> = {
  bold: false,
  italic: false,
  code: false,
  bulletList: false,
  orderedList: false,
  blockquote: false,
}

const smallButton =
  'inline-flex h-7 w-7 items-center justify-center rounded-md transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-50'

export interface CommentEditorProps {
  tableId: string
  recordId: string
  /** The comment being edited, as HTML; empty for a new comment. */
  initial?: string
  submitLabel: string
  /** Lets files be picked to attach once the comment is written. */
  allowFiles?: boolean
  busy?: boolean
  /** Resolves true when the comment was saved, so the editor can empty. */
  onSubmit: (html: string, files: File[]) => Promise<boolean>
  onCancel?: () => void
}

/**
 * The comment composer: Tiptap with a small toolbar, @mentions of members
 * who may see the record, and optional files. Loaded on demand, so the
 * drawer stays light for those who only read.
 */
export function CommentEditor({
  tableId,
  recordId,
  initial = '',
  submitLabel,
  allowFiles,
  busy,
  onSubmit,
  onCancel,
}: CommentEditorProps) {
  const { t } = useI18n()
  const listId = useId()
  const fileInput = useRef<HTMLInputElement>(null)
  const [files, setFiles] = useState<File[]>([])
  const [mention, setMention] = useState<MentionQuery | null>(null)
  const [active, setActive] = useState(0)
  const query = useDebouncedValue(mention?.query ?? null, 150)
  const members = useMentionable(tableId, recordId, mention ? (query ?? '') : null)
  const options = mention ? (members.data ?? []) : []

  // The keyboard handler is set once; it reads the latest state from here.
  const state = useRef({ mention, options, active, submit: () => {}, cancel: onCancel })
  const editorRef = useRef<Editor | null>(null)

  const pick = (member: MentionableMember) => {
    const editor = editorRef.current
    const at = state.current.mention
    if (!editor || !at) return
    editor
      .chain()
      .focus()
      .insertContentAt({ from: at.from, to: at.to }, [
        { type: 'mention', attrs: { id: member.id, label: member.name } },
        { type: 'text', text: ' ' },
      ])
      .run()
    setMention(null)
  }

  const editor = useEditor({
    extensions: [
      StarterKit.configure({
        heading: false,
        horizontalRule: false,
        link: {
          openOnClick: false,
          autolink: true,
          HTMLAttributes: { rel: 'noopener noreferrer nofollow', target: '_blank' },
        },
      }),
      Mention,
    ],
    content: initial,
    // The page's Content Security Policy refuses inline styles; the few rules
    // ProseMirror needs are classes on EditorContent below.
    injectCSS: false,
    autofocus: initial ? 'end' : false,
    editorProps: {
      attributes: {
        role: 'textbox',
        'aria-multiline': 'true',
        'aria-label': t.commentEditorLabel,
        'aria-autocomplete': 'list',
        class: 'outline-none',
      },
      handleKeyDown: (_view, event) => {
        const current = state.current
        if (current.mention && current.options.length > 0) {
          if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
            event.preventDefault()
            const step = event.key === 'ArrowDown' ? 1 : -1
            setActive((current.active + step + current.options.length) % current.options.length)
            return true
          }
          if (event.key === 'Enter' || event.key === 'Tab') {
            event.preventDefault()
            const member = current.options[current.active]
            if (member) pick(member)
            return true
          }
        }
        if (event.key === 'Escape') {
          if (current.mention) {
            event.preventDefault()
            event.stopPropagation()
            setMention(null)
            return true
          }
          if (current.cancel) {
            event.preventDefault()
            event.stopPropagation()
            current.cancel()
            return true
          }
        }
        if ((event.metaKey || event.ctrlKey) && event.key === 'Enter') {
          event.preventDefault()
          current.submit()
          return true
        }
        return false
      },
    },
    onUpdate: ({ editor: e }) => {
      setMention(currentMention(e))
      setActive(0)
    },
    onSelectionUpdate: ({ editor: e }) => setMention(currentMention(e)),
  })
  editorRef.current = editor

  const marks =
    useEditorState({
      editor,
      selector: ({ editor: e }) => {
        if (!e) return NO_MARKS
        return {
          bold: e.isActive('bold'),
          italic: e.isActive('italic'),
          code: e.isActive('code'),
          bulletList: e.isActive('bulletList'),
          orderedList: e.isActive('orderedList'),
          blockquote: e.isActive('blockquote'),
        }
      },
    }) ?? NO_MARKS
  const empty = useEditorState({ editor, selector: ({ editor: e }) => !e || e.isEmpty }) ?? true

  const submit = () => {
    if (!editor || editor.isEmpty || busy) return
    void onSubmit(editor.getHTML(), files).then((saved) => {
      if (saved && !initial) {
        editor.commands.clearContent(true)
        setFiles([])
      }
    })
  }
  state.current = { mention, options, active, submit, cancel: onCancel }

  useEffect(() => {
    if (active >= options.length) setActive(0)
  }, [active, options.length])

  const showList = Boolean(mention) && members.isSuccess
  return (
    <div className="relative flex flex-col rounded-xl border border-[var(--db-border)] bg-[var(--db-surface)] text-[var(--db-text)]">
      <div
        role="toolbar"
        aria-label={t.toolbarFormatting}
        className="flex flex-wrap items-center gap-0.5 border-b border-[var(--db-border-subtle)] px-2 py-1"
      >
        {TOOLBAR.map(({ key, labelKey, icon: Icon, run }) => (
          <button
            key={key}
            type="button"
            aria-label={t[labelKey]}
            aria-pressed={marks[key]}
            disabled={!editor}
            onClick={() => editor && run(editor)}
            className={`${smallButton} ${
              marks[key]
                ? 'bg-[var(--db-accent-soft)] text-[var(--db-accent)]'
                : 'text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)]'
            }`}
          >
            <Icon aria-hidden={true} className="h-3.5 w-3.5" />
          </button>
        ))}
        {allowFiles ? (
          <>
            <button
              type="button"
              aria-label={t.commentAttach}
              title={t.commentAttach}
              className={`${smallButton} ml-auto text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)]`}
              onClick={() => fileInput.current?.click()}
            >
              <Paperclip aria-hidden={true} className="h-3.5 w-3.5" />
            </button>
            <input
              ref={fileInput}
              type="file"
              multiple
              hidden
              onChange={(e) => {
                const picked = Array.from(e.target.files ?? [])
                setFiles((current) => [...current, ...picked])
                e.target.value = ''
              }}
            />
          </>
        ) : null}
      </div>
      <EditorContent
        editor={editor}
        data-placeholder={t.commentPlaceholder}
        aria-controls={showList ? listId : undefined}
        className="max-h-60 min-h-16 overflow-y-auto px-3 py-2 text-sm leading-relaxed [&_.ProseMirror]:min-h-12 [&_.ProseMirror]:whitespace-pre-wrap [&_.ProseMirror]:break-words [&_.ProseMirror]:outline-none [&_.ProseMirror_a]:text-[var(--db-accent)] [&_.ProseMirror_a]:underline [&_.ProseMirror_blockquote]:border-l-2 [&_.ProseMirror_blockquote]:border-[var(--db-border)] [&_.ProseMirror_blockquote]:pl-3 [&_.ProseMirror_code]:rounded [&_.ProseMirror_code]:bg-[var(--db-surface-muted)] [&_.ProseMirror_code]:px-1 [&_.ProseMirror_ol]:list-decimal [&_.ProseMirror_ol]:pl-5 [&_.ProseMirror_p]:my-1 [&_.ProseMirror_ul]:list-disc [&_.ProseMirror_ul]:pl-5 [&_[data-type=mention]]:rounded [&_[data-type=mention]]:bg-[var(--db-accent-soft)] [&_[data-type=mention]]:px-1 [&_[data-type=mention]]:text-[var(--db-accent)]"
      />
      {empty ? (
        <p
          aria-hidden="true"
          className="pointer-events-none absolute top-11 left-3 text-sm text-[var(--db-text-muted)]"
        >
          {t.commentPlaceholder}
        </p>
      ) : null}
      {showList ? (
        <div
          id={listId}
          role="listbox"
          aria-label={t.commentMentions}
          className="mx-2 mb-2 max-h-48 overflow-y-auto rounded-lg border border-[var(--db-border)] bg-[var(--db-surface-elevated)] py-1 shadow-lg"
        >
          {options.length === 0 ? (
            <p className="px-3 py-1.5 text-xs text-[var(--db-text-muted)]">
              {t.commentMentionNone}
            </p>
          ) : (
            options.map((member, index) => (
              <button
                key={member.id}
                type="button"
                role="option"
                aria-selected={index === active}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => pick(member)}
                className={`block w-full px-3 py-1.5 text-left text-sm ${
                  index === active ? 'bg-[var(--db-accent-soft)] text-[var(--db-accent)]' : ''
                }`}
              >
                {member.name}
              </button>
            ))
          )}
        </div>
      ) : null}
      {files.length ? (
        <ul className="flex flex-wrap gap-1.5 px-3 pb-2">
          {files.map((file, index) => (
            <li
              key={`${file.name}-${file.size}-${file.lastModified}`}
              className="inline-flex items-center gap-1 rounded bg-[var(--db-surface-subtle)] px-1.5 py-0.5 text-xs"
            >
              {file.name}
              <button
                type="button"
                aria-label={`${t.cancel}: ${file.name}`}
                onClick={() => setFiles((current) => current.filter((_, i) => i !== index))}
              >
                <X aria-hidden={true} className="h-3 w-3" />
              </button>
            </li>
          ))}
        </ul>
      ) : null}
      <div className="flex items-center justify-end gap-2 border-t border-[var(--db-border-subtle)] px-3 py-1.5">
        {onCancel ? (
          <button
            type="button"
            onClick={onCancel}
            className="rounded-md border border-[var(--db-border)] px-2.5 py-1 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
          >
            {t.cancel}
          </button>
        ) : null}
        <button
          type="button"
          onClick={submit}
          disabled={empty || busy}
          className="rounded-md bg-[var(--db-accent)] px-2.5 py-1 text-xs font-medium text-[var(--db-accent-text)] hover:bg-[var(--db-accent-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-50"
        >
          {submitLabel}
        </button>
      </div>
    </div>
  )
}
