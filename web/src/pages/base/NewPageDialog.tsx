import { useNavigate } from '@tanstack/react-router'
import { useEffect, useRef } from 'react'
import { Modal } from '../../components/Modal'
import { useToast } from '../../components/Toast'
import { focusRing } from '../../components/ui'
import { describe as describeError } from '../../lib/api/errors'
import {
  type PageTemplate,
  useCreateFromTemplate,
  usePageTemplates,
} from '../../lib/api/pageTemplates'
import { fill, useI18n } from '../../lib/i18n'
import { usePageText } from '../../locales/pages'

const card = `block w-full rounded-xl border border-[var(--db-border)] bg-[var(--db-surface)] px-3 py-2.5 text-left hover:bg-[var(--db-surface-hover)] disabled:opacity-60 disabled:hover:bg-[var(--db-surface)] ${focusRing}`

/** What a new page starts as: blank, or a built-in one over the base's tables. */
export default function NewPageDialog({
  baseId,
  busy,
  chosen,
  onBlank,
  onClose,
}: {
  baseId: string
  busy: boolean
  /** The id of a template that a suggestion chose: marked and focused. */
  chosen?: string
  onBlank: () => void
  onClose: () => void
}) {
  const text = usePageText()
  const { t, locale } = useI18n()
  const navigate = useNavigate()
  const { notify } = useToast()
  const query = usePageTemplates(baseId, locale)
  const create = useCreateFromTemplate(baseId, locale)
  const pending = busy || create.isPending
  const chosenRef = useRef<HTMLButtonElement>(null)
  const loaded = !!query.data
  useEffect(() => {
    if (loaded) chosenRef.current?.focus()
  }, [loaded])
  const list = (names: string[]) => new Intl.ListFormat(locale).format(names)

  const use = (template: PageTemplate) =>
    create.mutate(template, {
      onSuccess: ({ page }) => {
        onClose()
        void navigate({
          to: '/bases/$baseId/pages/$pageId',
          params: { baseId, pageId: page.id },
        })
      },
      onError: (error) => notify(describeError(error), 'error'),
    })

  return (
    <Modal
      open
      onClose={onClose}
      title={text.pagesNew}
      closeLabel={t.close}
      maxWidthClass="max-w-lg"
    >
      <button type="button" className={card} disabled={pending} onClick={onBlank}>
        <span className="block text-sm font-semibold">{text.templateBlank}</span>
        <span className="block text-xs text-[var(--db-text-muted)]">{text.templateBlankAbout}</span>
      </button>
      <h2 className="mt-4 mb-2 text-sm font-semibold">{text.templateHeading}</h2>
      {query.error ? (
        <p role="alert" className="text-sm text-[var(--db-danger)]">
          {describeError(query.error)}
        </p>
      ) : query.data ? (
        <ul className="space-y-2">
          {query.data.templates.map((template) => {
            const blocked = !template.fits && !query.data.canCreateTables
            return (
              <li key={template.id}>
                <button
                  type="button"
                  ref={template.id === chosen ? chosenRef : undefined}
                  aria-current={template.id === chosen || undefined}
                  className={`${card} ${template.id === chosen ? 'border-[var(--db-accent)] ring-2 ring-[var(--db-accent)]' : ''}`}
                  disabled={pending || blocked}
                  onClick={() => use(template)}
                >
                  <span className="block text-sm font-semibold">
                    <span aria-hidden="true">{template.icon} </span>
                    {template.name}
                  </span>
                  <span className="block text-xs text-[var(--db-text-muted)]">
                    {template.description}
                  </span>
                  <span className="mt-1 block text-xs font-medium break-words">
                    {template.fits
                      ? fill(text.templateUses, { tables: list(template.uses) })
                      : fill(blocked ? text.templateNeeds : text.templateCreates, {
                          tables: list(template.creates),
                        })}
                  </span>
                </button>
              </li>
            )
          })}
        </ul>
      ) : (
        <output className="block text-sm text-[var(--db-text-muted)]">{t.loading}</output>
      )}
    </Modal>
  )
}
