// "Apply" of a suggested page: the "New page" dialog with that template chosen.
// Loaded on demand.
import { useNewPage } from '../pages/base/PagesSidebar'
import { Button } from './ui'

export default function PageSuggestion({
  baseId,
  template,
  text,
  label,
  disabled,
}: {
  baseId: string
  template: string
  text: string
  label: string
  disabled: boolean
}) {
  const newPage = useNewPage(baseId)
  return (
    <>
      <Button aria-label={label} disabled={disabled} onClick={() => newPage.start(template)}>
        {text}
      </Button>
      {newPage.dialog}
    </>
  )
}
