import { unwrap } from './api/errors'
import {
  type Attachment,
  attachmentDownloadTicket,
  deleteAttachment,
  uploadAttachment,
} from './api/generated'

export type { Attachment }

export interface AttachmentCellPath {
  tableId: string
  recordId: string
  fieldId: string
}

export function attachedFiles(value: unknown): Attachment[] {
  return Array.isArray(value)
    ? value.filter((item): item is Attachment =>
        Boolean(
          item &&
            typeof item.id === 'string' &&
            typeof item.name === 'string' &&
            typeof item.contentType === 'string',
        ),
      )
    : []
}

export function isAttachmentImage(file: Attachment): boolean {
  return ['image/jpeg', 'image/png', 'image/gif', 'image/webp'].includes(file.contentType)
}

export function attachmentMedia(
  path: AttachmentCellPath,
  id: string,
  variant: 'preview' | 'thumbnail',
): string {
  return `/api/v1/tables/${path.tableId}/records/${path.recordId}/fields/${path.fieldId}/attachments/${id}?variant=${variant}`
}

export async function uploadFile(path: AttachmentCellPath, file: File): Promise<Attachment> {
  return unwrap(uploadAttachment({ path, body: { file } }))
}

export async function removeFile(path: AttachmentCellPath, attachmentId: string): Promise<void> {
  const response = await deleteAttachment({ path: { ...path, attachmentId } })
  if (!response.response?.ok) await unwrap(Promise.resolve(response))
}

export async function downloadFiles(path: AttachmentCellPath, file?: Attachment): Promise<void> {
  const { url } = await unwrap(attachmentDownloadTicket({ path, body: { attachmentId: file?.id } }))
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = file?.name ?? 'attachments.zip'
  anchor.click()
}
