// Who sees the page. A change takes effect at once, because access is no part
// of a version.
import { useState } from 'react'
import { Select } from '../../../components/ui'
import { describe as describeError } from '../../../lib/api/errors'
import type { Page } from '../../../lib/api/pages'
import { usePageText } from '../../../locales/pages'
import { savePage } from './api'
import { Row } from './Row'

export function PageAccessSelect({ page, onSaved }: { page: Page; onSaved: (page: Page) => void }) {
  const text = usePageText()
  const [pending, setPending] = useState(false)
  const [error, setError] = useState<string>()
  const change = async (access: Page['access']) => {
    setPending(true)
    setError(undefined)
    try {
      onSaved(await savePage(page.id, { access }))
    } catch (problem) {
      setError(describeError(problem))
    } finally {
      setPending(false)
    }
  }
  return (
    <div>
      <Row label={text.editorAccess} help={text.editorAccessHelp}>
        <Select
          value={page.access}
          disabled={pending}
          onChange={(event) => void change(event.target.value as Page['access'])}
        >
          <option value="base">{text.editorAccessBase}</option>
          <option value="draft">{text.editorAccessDraft}</option>
          {page.access === 'roles' ? <option value="roles">{text.editorAccessRoles}</option> : null}
        </Select>
      </Row>
      {error ? (
        <p role="alert" className="mt-1 text-xs text-[var(--db-danger)]">
          {error}
        </p>
      ) : null}
    </div>
  )
}
