// A request to paste into the person's own AI agent, which then builds the
// page with the page tools (docs/MCP.md).
import { Modal } from '../../../components/Modal'
import { Button, inputCompact } from '../../../components/ui'
import type { Page } from '../../../lib/api/pages'
import { fill, useI18n } from '../../../lib/i18n'
import { useCopy } from '../../../lib/useCopy'
import { usePageText } from '../../../locales/pages'

export function AskAgentDialog({
  open,
  page,
  unsaved,
  onConnect,
  onClose,
}: {
  open: boolean
  page: Page
  /** There are changes that an agent would not see. */
  unsaved: boolean
  /** Opens the instructions for connecting an agent. */
  onConnect: () => void
  onClose: () => void
}) {
  const { t } = useI18n()
  const text = usePageText()
  const copy = useCopy()
  const request = fill(text.editorAskText, {
    name: page.name,
    id: page.id,
    url: `${window.location.origin}/bases/${page.baseId}/pages/${page.id}`,
  })
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={text.editorAsk}
      closeLabel={t.close}
      maxWidthClass="max-w-xl"
    >
      <div className="space-y-3 text-sm">
        <p>{text.editorAskIntro}</p>
        <textarea
          readOnly
          aria-label={text.editorAskRequest}
          rows={9}
          className={`${inputCompact} font-mono !text-xs`}
          value={request}
          onFocus={(event) => event.currentTarget.select()}
        />
        {unsaved ? (
          <p className="text-xs text-[var(--db-text-muted)]">{text.editorAskUnsaved}</p>
        ) : null}
        <div className="flex flex-wrap gap-2">
          <Button onClick={() => void copy(request, text.editorAskCopied)}>
            {text.editorAskCopy}
          </Button>
          <Button
            variant="quiet"
            onClick={() => {
              onClose()
              onConnect()
            }}
          >
            {text.editorAskConnect}
          </Button>
        </div>
        <p className="text-xs text-[var(--db-text-muted)]">{text.editorAskNeeds}</p>
      </div>
    </Modal>
  )
}
