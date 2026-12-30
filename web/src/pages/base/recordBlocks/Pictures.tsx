// The pictures of a record: one large, the others to choose from, and each of
// them in full on demand.
import { useState } from 'react'
import { Modal } from '../../../components/Modal'
import { focusRing } from '../../../components/ui'
import {
  type AttachmentCellPath,
  attachedFiles,
  attachmentMedia,
  isAttachmentImage,
} from '../../../lib/attachments'
import { fill, useI18n } from '../../../lib/i18n'
import { usePageText } from '../../../locales/pages'

export function Pictures({ path, value }: { path: AttachmentCellPath; value: unknown }) {
  const { t } = useI18n()
  const text = usePageText()
  const images = attachedFiles(value).filter(isAttachmentImage)
  const [chosen, setChosen] = useState<string>()
  const [large, setLarge] = useState(false)
  const shown = images.find(({ id }) => id === chosen) ?? images[0]
  if (!shown) return null
  return (
    <div className="min-w-0 space-y-2">
      <button
        type="button"
        aria-label={fill(text.pageImageLarge, { name: shown.name })}
        onClick={() => setLarge(true)}
        className={`block w-full overflow-hidden rounded-lg bg-[var(--db-surface-muted)] ${focusRing}`}
      >
        <img
          alt={shown.name}
          src={attachmentMedia(path, shown.id, 'preview')}
          className="max-h-[28rem] w-full object-contain"
        />
      </button>
      {images.length > 1 ? (
        <ul className="flex flex-wrap gap-2">
          {images.map((image) => (
            <li key={image.id}>
              <button
                type="button"
                aria-pressed={image.id === shown.id}
                onClick={() => setChosen(image.id)}
                className={`block size-14 overflow-hidden rounded-md border-2 ${
                  image.id === shown.id ? 'border-[var(--db-accent)]' : 'border-transparent'
                } ${focusRing}`}
              >
                <img
                  alt={image.name}
                  loading="lazy"
                  src={attachmentMedia(
                    path,
                    image.id,
                    image.hasThumbnail ? 'thumbnail' : 'preview',
                  )}
                  className="size-full object-cover"
                />
              </button>
            </li>
          ))}
        </ul>
      ) : null}
      <Modal
        open={large}
        onClose={() => setLarge(false)}
        title={shown.name}
        closeLabel={t.close}
        maxWidthClass="max-w-5xl"
      >
        <img
          alt={shown.name}
          src={attachmentMedia(path, shown.id, 'preview')}
          className="max-h-[80dvh] w-full object-contain"
        />
      </Modal>
    </div>
  )
}
