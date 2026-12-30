// The history of a page: its versions, newest first. Choosing one shows it.
import { focusRing } from '../../../components/ui'
import { describe as describeError } from '../../../lib/api/errors'
import { fill, useI18n } from '../../../lib/i18n'
import { type PageMessages, usePageText } from '../../../locales/pages'
import { usePageVersions } from './api'
import { keepInList } from './focus'
import { SoftButton } from './SoftButton'

export interface VersionLine {
  version: number
  authorName?: string
  source: string
  createdAt: string
}

/** Who made a version, when, and through what. */
export function versionLine(line: VersionLine, text: PageMessages, locale: string): string {
  const when = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' }).format(
    new Date(line.createdAt),
  )
  const parts = [line.authorName || text.editorUnknownAuthor, when]
  if (line.source === 'mcp') parts.push(text.editorByAgent)
  else if (line.source !== 'web' && line.source !== 'page') parts.push(text.editorByApi)
  return parts.join(' · ')
}

export function Versions({
  pageId,
  current,
  shown,
  onShow,
}: {
  pageId: string
  /** The version that the page is at. */
  current: number
  /** The version that is shown now. */
  shown: number | undefined
  onShow: (version: number | undefined) => void
}) {
  const { t, locale } = useI18n()
  const text = usePageText()
  const query = usePageVersions(pageId)
  const versions = (query.data?.pages ?? []).flatMap((page) => page.versions)
  if (query.isError) {
    return (
      <p role="alert" className="text-sm text-[var(--db-danger)]">
        {describeError(query.error)}
      </p>
    )
  }
  if (query.isPending) return <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
  return (
    <div data-focus-scope className="space-y-3">
      <p className="text-xs text-[var(--db-text-muted)]">{text.editorHistoryHelp}</p>
      <ol className="space-y-1">
        {versions.map((version) => (
          <li key={version.version}>
            <button
              type="button"
              data-list="version"
              aria-pressed={shown === version.version}
              onClick={() => onShow(shown === version.version ? undefined : version.version)}
              className={`w-full rounded-md px-2 py-1.5 text-left text-sm hover:bg-[var(--db-surface-hover)] aria-pressed:bg-[var(--db-accent-soft)] ${focusRing}`}
            >
              <span className="block font-medium">
                {fill(text.editorVersion, { version: version.version })}
                {version.version === current ? ` (${text.editorCurrent})` : ''}
              </span>
              <span className="block text-xs text-[var(--db-text-muted)]">
                {versionLine(version, text, locale)}
              </span>
            </button>
          </li>
        ))}
      </ol>
      {query.hasNextPage ? (
        <SoftButton
          variant="quiet"
          off={query.isFetchingNextPage}
          onClick={(event) => {
            const list = event.currentTarget.closest<HTMLElement>('[data-focus-scope]')
            const before = versions.length
            // The button goes with the last part: the first of it has the focus then.
            void query.fetchNextPage().then((result) => {
              if (!result.hasNextPage && list) keepInList(list, 'version', before)
            })
          }}
        >
          {text.editorOlder}
        </SoftButton>
      ) : null}
    </div>
  )
}
