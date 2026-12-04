import { Download, Paperclip, Trash2, Upload } from 'lucide-react'
import { useId, useRef, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import {
  type Attachment,
  type AttachmentCellPath,
  attachedFiles,
  attachmentMedia,
  downloadFiles,
  isAttachmentImage,
  removeFile,
} from '../lib/attachments'
import { fill, useI18n } from '../lib/i18n'
import { Modal } from './Modal'

const control =
  'inline-flex min-h-8 items-center gap-1.5 rounded-md border border-[var(--db-border)] px-2.5 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-60'

interface AttachmentFieldProps {
  name: string
  path: AttachmentCellPath
  value: unknown
  onUpload: (files: File[]) => Promise<void>
  onChanged: () => void
  /** Shows and downloads the files, without upload or removal. */
  readOnly?: boolean
}

export function AttachmentField({
  name,
  path,
  value,
  onUpload,
  onChanged,
  readOnly = false,
}: AttachmentFieldProps) {
  const { t, locale } = useI18n()
  const label = useId()
  const chooser = useRef<HTMLInputElement>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [preview, setPreview] = useState<Attachment>()
  const files = attachedFiles(value)
  const sizeFormat = new Intl.NumberFormat(locale, {
    style: 'unit',
    maximumFractionDigits: 1,
    unit: 'kilobyte',
  })

  const run = async (action: () => Promise<void>) => {
    if (busy) return
    setBusy(true)
    setError(undefined)
    try {
      await action()
    } catch (error) {
      setError(describeError(error))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section
      aria-labelledby={label}
      aria-busy={busy}
      onDragOver={(event) => {
        if (event.dataTransfer.types.includes('Files')) event.preventDefault()
      }}
      onDrop={(event) => {
        if (readOnly || !event.dataTransfer.files.length) return
        event.preventDefault()
        const incoming = Array.from(event.dataTransfer.files)
        void run(() => onUpload(incoming))
      }}
      onPaste={(event) => {
        if (readOnly || !event.clipboardData.files.length) return
        event.preventDefault()
        event.stopPropagation()
        const incoming = Array.from(event.clipboardData.files)
        void run(() => onUpload(incoming))
      }}
      className="space-y-2"
    >
      <h2 id={label} className="text-sm font-medium">
        {name}
      </h2>
      <ul className="space-y-1">
        {files.map((file) => {
          const canPreview = isAttachmentImage(file) || file.contentType === 'application/pdf'
          return (
            <li
              key={file.id}
              className="flex items-center gap-2 rounded-md border border-[var(--db-border-subtle)] p-1.5"
            >
              {canPreview ? (
                <button
                  type="button"
                  aria-label={fill(t.attachmentPreview, { name: file.name })}
                  disabled={busy}
                  onClick={() => setPreview(file)}
                  className="flex size-10 shrink-0 items-center justify-center overflow-hidden rounded bg-[var(--db-surface-muted)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
                >
                  {isAttachmentImage(file) ? (
                    <img
                      alt=""
                      className="h-full w-full object-cover"
                      loading="lazy"
                      src={attachmentMedia(
                        path,
                        file.id,
                        file.hasThumbnail ? 'thumbnail' : 'preview',
                      )}
                    />
                  ) : (
                    <Paperclip aria-hidden="true" size={16} />
                  )}
                </button>
              ) : (
                <Paperclip aria-hidden="true" size={16} className="mx-3 shrink-0" />
              )}
              <div className="min-w-0 flex-1">
                <p className="truncate text-sm font-medium" title={file.name}>
                  {file.name}
                </p>
                <p className="text-xs text-[var(--db-text-muted)]">
                  {sizeFormat.format(file.size / 1000)}
                </p>
              </div>
              <button
                type="button"
                className={control}
                disabled={busy}
                aria-label={fill(t.attachmentDownload, { name: file.name })}
                onClick={() => void run(() => downloadFiles(path, file))}
              >
                <Download aria-hidden="true" size={14} />
              </button>
              {readOnly ? null : (
                <button
                  type="button"
                  className={control}
                  disabled={busy}
                  aria-label={fill(t.attachmentRemove, { name: file.name })}
                  onClick={() =>
                    void run(async () => {
                      await removeFile(path, file.id)
                      onChanged()
                    })
                  }
                >
                  <Trash2 aria-hidden="true" size={14} />
                </button>
              )}
            </li>
          )
        })}
      </ul>
      <input
        type="file"
        multiple
        ref={chooser}
        hidden
        onChange={(event) => {
          const incoming = Array.from(event.currentTarget.files ?? [])
          event.currentTarget.value = ''
          if (incoming.length) void run(() => onUpload(incoming))
        }}
      />
      <div className="flex flex-wrap gap-2">
        {readOnly ? null : (
          <button
            type="button"
            className={control}
            disabled={busy}
            aria-label={fill(t.attachmentUploadTo, { name })}
            onClick={() => chooser.current?.click()}
          >
            <Upload aria-hidden="true" size={14} />
            {t.attachmentUpload}
          </button>
        )}
        {files.length ? (
          <button
            type="button"
            className={control}
            disabled={busy}
            onClick={() => void run(() => downloadFiles(path))}
          >
            <Download aria-hidden="true" size={14} />
            {t.attachmentArchive}
          </button>
        ) : null}
      </div>
      {busy ? (
        <p role="status" className="text-xs text-[var(--db-text-muted)]">
          {t.saving}
        </p>
      ) : null}
      {error ? (
        <p role="alert" className="text-xs text-[var(--db-danger)]">
          {error}
        </p>
      ) : null}
      <Modal
        open={Boolean(preview)}
        onClose={() => setPreview(undefined)}
        title={preview?.name ?? t.fieldTypeAttachment}
        closeLabel={t.close}
        maxWidthClass="max-w-3xl"
      >
        {preview ? (
          isAttachmentImage(preview) ? (
            <img
              alt={preview.name}
              src={attachmentMedia(path, preview.id, 'preview')}
              className="max-h-[70dvh] w-full object-contain"
            />
          ) : (
            <iframe
              title={preview.name}
              src={attachmentMedia(path, preview.id, 'preview')}
              referrerPolicy="no-referrer"
              className="h-[65dvh] w-full rounded"
            />
          )
        ) : null}
      </Modal>
    </section>
  )
}

export function AttachmentGridCell({
  path,
  value,
  onOpen,
}: {
  path: AttachmentCellPath
  value: unknown
  onOpen?: () => void
}) {
  const { t } = useI18n()
  const files = attachedFiles(value)
  return (
    <button
      type="button"
      onClick={onOpen}
      aria-label={t.attachmentManage}
      className="flex h-full w-full min-w-0 items-center gap-1 rounded px-1 text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
    >
      {files
        .slice(0, 3)
        .map((file) =>
          isAttachmentImage(file) ? (
            <img
              key={file.id}
              alt={file.name}
              loading="lazy"
              src={attachmentMedia(path, file.id, file.hasThumbnail ? 'thumbnail' : 'preview')}
              className="size-6 shrink-0 rounded object-cover"
            />
          ) : (
            <Paperclip key={file.id} size={15} aria-label={file.name} />
          ),
        )}
      {!files.length ? <Paperclip aria-hidden="true" size={15} /> : null}
      {files.length > 3 ? <span className="text-xs">+{files.length - 3}</span> : null}
    </button>
  )
}

export function AttachmentCover({
  path,
  value,
  fit = 'cover',
}: {
  path: AttachmentCellPath
  value: unknown
  fit?: 'cover' | 'contain'
}) {
  const photo = attachedFiles(value).find(isAttachmentImage)
  if (!photo) return null
  return (
    <img
      alt={photo.name}
      loading="lazy"
      src={attachmentMedia(path, photo.id, photo.hasThumbnail ? 'thumbnail' : 'preview')}
      className={`h-36 w-full rounded-t-md bg-[var(--db-surface-muted)] ${fit === 'contain' ? 'object-contain' : 'object-cover'}`}
    />
  )
}

export function AttachmentCoverPicker({
  fields,
  fieldId,
  locked,
  onChange,
}: {
  fields: readonly { id: string; name: string }[]
  fieldId?: string
  locked: boolean
  onChange: (id?: string) => void
}) {
  const { t } = useI18n()
  if (!fields.length) return null
  return (
    <label className="inline-flex items-center gap-1.5 text-xs">
      {t.attachmentCover}
      <select
        className={control}
        disabled={locked}
        value={fieldId ?? ''}
        onChange={(event) => onChange(event.target.value || undefined)}
      >
        <option value="">{t.calendarNoEnd}</option>
        {fields.map((field) => (
          <option key={field.id} value={field.id}>
            {field.name}
          </option>
        ))}
      </select>
    </label>
  )
}
