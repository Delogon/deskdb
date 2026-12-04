// Comments on records: the discussion in the record drawer (docs/COMMENTS.md).
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  type Attachment,
  type Comment,
  commentAttachmentTicket,
  createRecordComment,
  deleteCommentAttachment,
  deleteRecordComment,
  listMentionableMembers,
  listRecordComments,
  type MentionableMember,
  updateRecordComment,
  uploadCommentAttachment,
} from './generated'
import { keys } from './queries'

export type { Comment, MentionableMember }

export const commentKeys = {
  /** Every comment query of a table, for a realtime event about it. */
  table: (tableId: string) => ['comments', tableId] as const,
  record: (tableId: string, recordId: string) => ['comments', tableId, recordId] as const,
  mentionable: (tableId: string, recordId: string, query: string) =>
    ['comments-mentionable', tableId, recordId, query] as const,
}

/** A record's comments, newest first, a page at a time. */
export function useRecordComments(tableId: string | undefined, recordId: string | undefined) {
  return useInfiniteQuery({
    queryKey: commentKeys.record(tableId ?? '', recordId ?? ''),
    queryFn: ({ pageParam }) =>
      unwrap(
        listRecordComments({
          path: { tableId: tableId ?? '', recordId: recordId ?? '' },
          query: { cursor: pageParam || undefined },
        }),
      ),
    initialPageParam: '',
    getNextPageParam: (last) => last.nextCursor || undefined,
    enabled: Boolean(tableId && recordId),
  })
}

/** Members who may be mentioned on the record: those who may see it. */
export function useMentionable(tableId: string, recordId: string, query: string | null) {
  return useQuery({
    queryKey: commentKeys.mentionable(tableId, recordId, query ?? ''),
    queryFn: () =>
      unwrap(listMentionableMembers({ path: { tableId, recordId }, query: { q: query ?? '' } })),
    enabled: query !== null,
    staleTime: 30_000,
  })
}

/** Writes, changes and deletes the comments of one record. */
export function useCommentActions(tableId: string, recordId: string) {
  const queryClient = useQueryClient()
  const settle = () => {
    void queryClient.invalidateQueries({ queryKey: commentKeys.record(tableId, recordId) })
    // A new comment shows in the record's history.
    void queryClient.invalidateQueries({ queryKey: [...keys.record(tableId, recordId), 'history'] })
  }
  return {
    create: useMutation({
      mutationFn: async ({ body, files }: { body: string; files: readonly File[] }) => {
        const comment = await unwrap(
          createRecordComment({ path: { tableId, recordId }, body: { body } }),
        )
        const failed: string[] = []
        for (const file of files) {
          try {
            await unwrap(
              uploadCommentAttachment({ path: { commentId: comment.id }, body: { file } }),
            )
          } catch {
            failed.push(file.name)
          }
        }
        return { comment, failed }
      },
      onSettled: settle,
    }),
    update: useMutation({
      mutationFn: async ({ commentId, body }: { commentId: string; body: string }) =>
        unwrap(updateRecordComment({ path: { commentId }, body: { body } })),
      onSettled: settle,
    }),
    remove: useMutation({
      mutationFn: async (commentId: string) => {
        const response = await deleteRecordComment({ path: { commentId } })
        if (!response.response?.ok) await unwrap(Promise.resolve(response))
      },
      onSettled: settle,
    }),
    removeFile: useMutation({
      mutationFn: async ({
        commentId,
        attachmentId,
      }: {
        commentId: string
        attachmentId: string
      }) => {
        const response = await deleteCommentAttachment({ path: { commentId, attachmentId } })
        if (!response.response?.ok) await unwrap(Promise.resolve(response))
      },
      onSettled: settle,
    }),
  }
}

/** The address of a comment file's preview or thumbnail. */
export function commentMedia(
  commentId: string,
  attachmentId: string,
  variant: 'preview' | 'thumbnail',
): string {
  return `/api/v1/comments/${commentId}/attachments/${attachmentId}?variant=${variant}`
}

/** Downloads a comment's file through a short-lived ticket. */
export async function downloadCommentFile(commentId: string, file: Attachment): Promise<void> {
  const { url } = await unwrap(
    commentAttachmentTicket({ path: { commentId, attachmentId: file.id } }),
  )
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = file.name
  anchor.click()
}
