import { useNavigate } from '@tanstack/react-router'
import { useEffect, useRef } from 'react'
import { Modal } from '../../components/Modal'
import { focusRing } from '../../components/ui'
import { describe as describeError } from '../../lib/api/errors'
import { useCreatePage } from '../../lib/api/pageList'
import {
  type PageTemplate,
  useCreateFromTemplate,
  usePageTemplates,
} from '../../lib/api/pageTemplates'
import { fill, useI18n } from '../../lib/i18n'
import { usePageText } from '../../locales/pages'

const card = `block w-full rounded-xl border border-[var(--db-border)] bg-[var(--db-surface)] px-3 py-2.5 text-left hover:bg-[var(--db-surface-hover)] disabled:opacity-60 disabled:hover:bg-[var(--db-surface)] aria-disabled:opacity-60 ${focusRing}`

/** What a new page starts as: blank, or a built-in one over the base's tables. */
export default function NewPageDialog({
  baseId,
  chosen,
  onClose,
}: {
  baseId: string
  /** The id of a template that a suggestion chose: marked and focused. */
  chosen?: string
  onClose: () => void
}) {
  const text = usePageText()
  const { t, locale } = useI18n()
  const navigate = useNavigate()
  const query = usePageTemplates(baseId, locale)
  const create = useCreateFromTemplate(baseId, locale)
  const blank = useCreatePage(baseId)
  const pending = blank.isPending || create.isPending
  const failed = blank.error ?? create.error
  // Two clicks arrive before the first one has rendered as pending.
  const started = useRef(false)
  const chosenRef = useRef<HTMLButtonElement>(null)
  const loaded = !!query.data
  useEffect(() => {
    if (loaded) chosenRef.current?.focus()
  }, [loaded])
  const list = (names: string[]) => new Intl.ListFormat(locale).format(names)

  // Closing the dialog meanwhile unmounts it, and these callbacks do not run:
  // the page is then in the list, and nothing opens by itself.
  const open = (pageId: string, search?: { edit: 1 }) => {
    onClose()
    void navigate({
      to: '/bases/$baseId/pages/$pageId',
      params: { baseId, pageId },
      search: search as never,
    })
  }
  const once = (run: (onError: () => void) => void) => {
    if (started.current) return
    started.current = true
    blank.reset()
    create.reset()
    run(() => {
      started.current = false
    })
  }
  const makeBlank = () =>
    once((onError) =>
      // The editor opens with edit=1.
      blank.mutate(text.pagesNewName, {
        onSuccess: (page) => open(page.id, { edit: 1 }),
        onError,
      }),
    )
  const use = (template: PageTemplate) =>
    once((onError) => create.mutate(template, { onSuccess: ({ page }) => open(page.id), onError }))

  return (
    <Modal
      open
      onClose={onClose}
      title={text.pagesNew}
      closeLabel={t.close}
      maxWidthClass="max-w-lg"
    >
      {failed ? (
        <p
          role="alert"
          ref={(node) => node?.scrollIntoView?.({ block: 'nearest' })}
          className="mb-3 text-sm text-[var(--db-danger)]"
        >
          {describeError(failed)}
        </p>
      ) : null}
      <button type="button" className={card} aria-disabled={pending} onClick={makeBlank}>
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
                  disabled={blocked}
                  aria-disabled={pending}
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
