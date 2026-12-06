import { fill, useI18n } from '../lib/i18n'
import { hostCanLookAlike, identifyingHost } from '../lib/oauthRedirect'

/**
 * Who vouches for an OAuth app, under its self-chosen name: the host of its
 * metadata document, or a note that it registered itself. Two apps with the
 * same name are told apart by this line.
 */
export function IdentifiedBy({
  client,
}: {
  client: { registration: string; metadataUrl?: string | null }
}) {
  const { t } = useI18n()
  const host = identifyingHost(client)
  if (!host) {
    return <p className="text-xs text-[var(--db-text-muted)]">{t.oauthSelfRegistered}</p>
  }
  return (
    <p className="break-all text-xs">
      {fill(t.oauthIdentifiedBy, { host })}
      {hostCanLookAlike(host) ? (
        <span className="ml-1 text-[var(--db-danger)]">{t.oauthLookalike}</span>
      ) : null}
    </p>
  )
}
