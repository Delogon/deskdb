import { Download, X } from 'lucide-react'
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import {
  type Comment,
  commentMedia,
  downloadCommentFile,
  useCommentActions,
  useRecordComments,
} from '../lib/api/comments'
import { describe as describeError } from '../lib/api/errors'
import { sanitizeComment } from '../lib/commentHtml'
import { fill, useI18n } from '../lib/i18n'

const CommentEditor = lazy(() =>
  import('./CommentEditor').then((module) => ({ default: module.CommentEditor })),
)

const textButton =
  'rounded px-1.5 py-0.5 text-xs text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'

/** A comment's body, sanitised with DOMPurify before it reaches the page. */
export function CommentBody({ html }: { html: string }) {
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    let current = true
    void sanitizeComment(html).then((clean) => {
      if (current && ref.current) ref.current.innerHTML = clean
    })
    return () => {
      current = false
    }
  }, [html])
  return (
    <div
      ref={ref}
      className="break-words text-sm leading-relaxed [&_a]:text-[var(--db-accent)] [&_a]:underline [&_blockquote]:border-l-2 [&_blockquote]:border-[var(--db-border)] [&_blockquote]:pl-3 [&_code]:rounded [&_code]:bg-[var(--db-surface-muted)] [&_code]:px-1 [&_ol]:list-decimal [&_ol]:pl-5 [&_p]:my-1 [&_pre]:overflow-x-auto [&_pre]:rounded [&_pre]:bg-[var(--db-surface-subtle)] [&_pre]:p-2 [&_ul]:list-disc [&_ul]:pl-5 [&_[data-type=mention]]:rounded [&_[data-type=mention]]:bg-[var(--db-accent-soft)] [&_[data-type=mention]]:px-1 [&_[data-type=mention]]:text-[var(--db-accent)]"
    />
  )
}

interface RecordCommentsProps {
  tableId: string
  recordId: string
  /** Whether the role may write comments. */
  canComment: boolean
  /** The comment a notification linked to, to scroll to and highlight. */
  focusId?: string
}

/** The discussion of a record, in its drawer. Kept live by realtime. */
export function RecordComments({ tableId, recordId, canComment, focusId }: RecordCommentsProps) {
  const { t, locale } = useI18n()
  const comments = useRecordComments(tableId, recordId)
  const actions = useCommentActions(tableId, recordId)
  const [editing, setEditing] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const list = comments.data?.pages.flatMap((page) => page.comments ?? []) ?? []
  const when = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' })
  const focused = useRef<HTMLLIElement>(null)
  const hasFocus = Boolean(focusId && list.some((c) => c.id === focusId))

  useEffect(() => {
    if (hasFocus) focused.current?.scrollIntoView?.({ block: 'center' })
  }, [hasFocus])

  const run = async (work: () => Promise<unknown>): Promise<boolean> => {
    setError(null)
    try {
      await work()
      return true
    } catch (err) {
      setError(describeError(err))
      return false
    }
  }

  const create = (body: string, files: File[]) =>
    run(async () => {
      const { failed } = await actions.create.mutateAsync({ body, files })
      if (failed.length) setError(fill(t.commentAttachFailed, { files: failed.join(', ') }))
    })

  const remove = (comment: Comment) => {
    if (!window.confirm(t.commentDeleteConfirm)) return
    void run(() => actions.remove.mutateAsync(comment.id))
  }

  return (
    <section
      aria-labelledby={`comments-${recordId}`}
      className="space-y-3 border-t border-[var(--db-border)] pt-4"
    >
      <h3 id={`comments-${recordId}`} className="text-sm font-semibold">
        {t.commentsTitle}
      </h3>
      {canComment ? (
        <Suspense fallback={<p className="text-xs text-[var(--db-text-muted)]">{t.loading}</p>}>
          <CommentEditor
            tableId={tableId}
            recordId={recordId}
            submitLabel={t.commentSend}
            allowFiles
            busy={actions.create.isPending}
            onSubmit={create}
          />
        </Suspense>
      ) : (
        <p className="text-xs text-[var(--db-text-muted)]">{t.commentsReadOnly}</p>
      )}
      {error ? (
        <p role="alert" className="whitespace-pre-wrap text-xs text-[var(--db-danger)]">
          {error}
        </p>
      ) : null}
      {comments.isError ? (
        <p role="alert" className="text-xs text-[var(--db-danger)]">
          {t.commentsFailed}
        </p>
      ) : comments.isPending ? (
        <p role="status" className="text-xs text-[var(--db-text-muted)]">
          {t.loading}
        </p>
      ) : list.length === 0 ? (
        <p className="text-xs text-[var(--db-text-muted)]">{t.commentsEmpty}</p>
      ) : (
        <ol className="space-y-3">
          {list.map((comment) => {
            const isFocus = comment.id === focusId
            return (
              <li
                key={comment.id}
                ref={isFocus ? focused : undefined}
                id={`comment-${comment.id}`}
                aria-current={isFocus ? 'true' : undefined}
                className={`space-y-1 rounded-lg p-2 ${
                  isFocus
                    ? 'bg-[var(--db-accent-soft)] ring-1 ring-[var(--db-accent)]'
                    : 'bg-[var(--db-surface-subtle)]'
                }`}
              >
                <p className="flex flex-wrap items-baseline gap-x-2 text-xs">
                  <span className="font-semibold">{comment.author?.name ?? t.historySomeone}</span>
                  <time dateTime={comment.createdAt} className="text-[var(--db-text-muted)]">
                    {when.format(new Date(comment.createdAt))}
                  </time>
                  {comment.editedAt ? (
                    <span className="text-[var(--db-text-muted)]">({t.commentEdited})</span>
                  ) : null}
                  <span className="ml-auto flex gap-1">
                    {comment.canEdit && editing !== comment.id ? (
                      <button
                        type="button"
                        className={textButton}
                        onClick={() => setEditing(comment.id)}
                      >
                        {t.commentEdit}
                      </button>
                    ) : null}
                    {comment.canDelete ? (
                      <button type="button" className={textButton} onClick={() => remove(comment)}>
                        {t.commentDelete}
                      </button>
                    ) : null}
                  </span>
                </p>
                {editing === comment.id ? (
                  <Suspense fallback={<p className="text-xs">{t.loading}</p>}>
                    <CommentEditor
                      tableId={tableId}
                      recordId={recordId}
                      initial={comment.body}
                      submitLabel={t.save}
                      busy={actions.update.isPending}
                      onCancel={() => setEditing(null)}
                      onSubmit={async (body) => {
                        const saved = await run(() =>
                          actions.update.mutateAsync({ commentId: comment.id, body }),
                        )
                        if (saved) setEditing(null)
                        return saved
                      }}
                    />
                  </Suspense>
                ) : (
                  <CommentBody html={comment.body} />
                )}
                {comment.attachments?.length ? (
                  <ul className="flex flex-wrap gap-1.5">
                    {comment.attachments.map((file) => (
                      <li
                        key={file.id}
                        className="inline-flex items-center gap-1 rounded border border-[var(--db-border)] bg-[var(--db-surface)] px-1.5 py-0.5 text-xs"
                      >
                        {file.hasThumbnail ? (
                          <img
                            src={commentMedia(comment.id, file.id, 'thumbnail')}
                            alt=""
                            className="h-6 w-6 rounded object-cover"
                          />
                        ) : null}
                        <span className="max-w-40 truncate">{file.name}</span>
                        <button
                          type="button"
                          aria-label={fill(t.attachmentDownload, { name: file.name })}
                          onClick={() => void run(() => downloadCommentFile(comment.id, file))}
                        >
                          <Download aria-hidden={true} className="h-3 w-3" />
                        </button>
                        {comment.canEdit ? (
                          <button
                            type="button"
                            aria-label={fill(t.attachmentRemove, { name: file.name })}
                            onClick={() =>
                              void run(() =>
                                actions.removeFile.mutateAsync({
                                  commentId: comment.id,
                                  attachmentId: file.id,
                                }),
                              )
                            }
                          >
                            <X aria-hidden={true} className="h-3 w-3" />
                          </button>
                        ) : null}
                      </li>
                    ))}
                  </ul>
                ) : null}
              </li>
            )
          })}
        </ol>
      )}
      {comments.hasNextPage ? (
        <button
          type="button"
          className={textButton}
          disabled={comments.isFetchingNextPage}
          onClick={() => void comments.fetchNextPage()}
        >
          {t.commentsLoadOlder}
        </button>
      ) : null}
    </section>
  )
}
