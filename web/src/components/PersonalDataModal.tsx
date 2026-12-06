import { ShieldAlert } from 'lucide-react'
import { describe as describeError } from '../lib/api/errors'
import type { PersonalDataField } from '../lib/api/generated'
import {
  useChangeBaseMemberPersonal,
  useChangeFieldPersonal,
  useChangeTablePersonal,
  usePersonalDataPage,
} from '../lib/api/personalData'
import { fill, type Messages, useI18n } from '../lib/i18n'
import { Modal } from './Modal'

const button =
  'rounded-md border border-[var(--db-border)] px-2.5 py-1 text-xs font-medium hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-50'

function sourceLabel(source: PersonalDataField['source'], t: Messages): string {
  switch (source) {
    case 'table':
      return t.personalSourceTable
    case 'computed':
      return t.personalSourceComputed
    case 'type':
      return t.personalSuggestedType
    case 'name':
      return t.personalSuggestedName
    default:
      return t.personalSourceField
  }
}

function memberSource(source: 'role' | 'base' | 'workspace', t: Messages): string {
  switch (source) {
    case 'role':
      return t.personalMemberAlways
    case 'base':
      return t.personalMemberBase
    case 'workspace':
      return t.personalMemberWorkspace
  }
}

function MarkButton({ field, personal }: { field: PersonalDataField; personal: boolean }) {
  const { t } = useI18n()
  const change = useChangeFieldPersonal(field.fieldId)
  return (
    <button
      type="button"
      className={button}
      disabled={change.isPending}
      aria-label={fill(personal ? t.personalUnmarkField : t.personalMarkField, {
        name: field.name,
        table: field.tableName,
      })}
      onClick={() => change.mutate({ personalData: !personal })}
    >
      {personal ? t.personalFieldUnmark : t.personalFieldMark}
    </button>
  )
}

/**
 * The "Personal data" page of a base: the fields marked as personal data,
 * the fields DeskDB suggests marking (one click marks one, nothing is marked
 * without it), the tables that are marked as a whole, who may see personal
 * data and which tokens may hand it on. Owners and admins see it.
 */
export function PersonalDataModal({
  open,
  onClose,
  baseId,
  baseName,
}: {
  open: boolean
  onClose: () => void
  baseId: string
  baseName: string
}) {
  const { t } = useI18n()
  const page = usePersonalDataPage(baseId, open)
  const table = useChangeTablePersonal()
  const override = useChangeBaseMemberPersonal(baseId)
  const data = page.data
  const error = page.error ?? table.error ?? override.error
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={fill(t.personalPageTitle, { name: baseName })}
      closeLabel={t.close}
      maxWidthClass="max-w-2xl"
    >
      <p className="mb-4 text-sm text-[var(--db-text-muted)]">{t.personalPageIntro}</p>
      {error ? (
        <p role="alert" className="mb-3 text-sm text-[var(--db-danger)]">
          {describeError(error)}
        </p>
      ) : null}
      {page.isPending ? <p role="status">{t.loading}</p> : null}
      {data ? (
        <div className="space-y-6">
          <section aria-labelledby="personal-fields">
            <h3 id="personal-fields" className="mb-2 text-sm font-semibold">
              {t.personalFieldsHeading}
            </h3>
            <ul className="divide-y divide-[var(--db-border-subtle)]">
              {(data.fields ?? []).map((field) => (
                <li
                  key={field.fieldId}
                  className="flex items-center justify-between gap-3 py-2 text-sm"
                >
                  <span className="min-w-0 truncate">
                    {field.tableName}: {field.name}
                    <span className="ml-2 text-xs text-[var(--db-text-muted)]">
                      {sourceLabel(field.source, t)}
                    </span>
                  </span>
                  {field.source === 'field' ? <MarkButton field={field} personal /> : null}
                </li>
              ))}
            </ul>
            {(data.fields ?? []).length === 0 ? (
              <p className="text-sm text-[var(--db-text-muted)]">{t.personalFieldsNone}</p>
            ) : null}
          </section>

          {(data.suggestions ?? []).length > 0 ? (
            <section aria-labelledby="personal-suggested">
              <h3 id="personal-suggested" className="mb-2 text-sm font-semibold">
                <ShieldAlert aria-hidden="true" className="mr-1 inline h-4 w-4" />
                {t.personalSuggestedHeading}
              </h3>
              <ul className="divide-y divide-[var(--db-border-subtle)]">
                {(data.suggestions ?? []).map((field) => (
                  <li
                    key={field.fieldId}
                    className="flex items-center justify-between gap-3 py-2 text-sm"
                  >
                    <span className="min-w-0 truncate">
                      {field.tableName}: {field.name}
                      <span className="ml-2 text-xs text-[var(--db-text-muted)]">
                        {sourceLabel(field.source, t)}
                      </span>
                    </span>
                    <MarkButton field={field} personal={false} />
                  </li>
                ))}
              </ul>
            </section>
          ) : null}

          <section aria-labelledby="personal-tables">
            <h3 id="personal-tables" className="mb-2 text-sm font-semibold">
              {t.personalTablesHeading}
            </h3>
            <ul className="divide-y divide-[var(--db-border-subtle)]">
              {(data.tables ?? []).map((item) => (
                <li
                  key={item.tableId}
                  className="flex items-center justify-between gap-3 py-2 text-sm"
                >
                  <span>{item.name}</span>
                  <label className="flex items-center gap-1.5 text-xs">
                    <input
                      type="checkbox"
                      checked={item.personalData}
                      disabled={table.isPending}
                      aria-label={fill(t.personalTableSwitch, { name: item.name })}
                      onChange={(e) =>
                        table.mutate({ tableId: item.tableId, personalData: e.target.checked })
                      }
                    />
                    {t.personalTableWhole}
                  </label>
                </li>
              ))}
            </ul>
          </section>

          <section aria-labelledby="personal-members">
            <h3 id="personal-members" className="mb-2 text-sm font-semibold">
              {t.personalMembersHeading}
            </h3>
            <ul className="divide-y divide-[var(--db-border-subtle)]">
              {(data.members ?? []).map((member) => (
                <li
                  key={member.userId}
                  className="flex items-center justify-between gap-3 py-2 text-sm"
                >
                  <span className="min-w-0 truncate">
                    {member.name}
                    <span className="ml-2 text-xs text-[var(--db-text-muted)]">
                      {member.personalData ? t.personalMayYes : t.personalMayNo} ·{' '}
                      {memberSource(member.source, t)}
                    </span>
                  </span>
                  {member.source !== 'role' ? (
                    <select
                      aria-label={fill(t.personalBaseSetting, { name: member.name })}
                      value={member.source === 'base' ? String(member.personalData) : 'inherit'}
                      disabled={override.isPending}
                      onChange={(e) =>
                        override.mutate({
                          userId: member.userId,
                          personalData:
                            e.target.value === 'inherit' ? null : e.target.value === 'true',
                        })
                      }
                      className="rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2 py-1 text-xs"
                    >
                      <option value="inherit">{t.personalBaseInherit}</option>
                      <option value="true">{t.personalBaseAllow}</option>
                      <option value="false">{t.personalBaseDeny}</option>
                    </select>
                  ) : null}
                </li>
              ))}
            </ul>
          </section>

          <section aria-labelledby="personal-tokens">
            <h3 id="personal-tokens" className="mb-2 text-sm font-semibold">
              {t.personalTokensHeading}
            </h3>
            {(data.tokens ?? []).length === 0 ? (
              <p className="text-sm text-[var(--db-text-muted)]">{t.personalTokensNone}</p>
            ) : (
              <ul className="divide-y divide-[var(--db-border-subtle)]">
                {(data.tokens ?? []).map((token) => (
                  <li key={token.tokenId} className="py-2 text-sm">
                    {token.name}
                    <span className="ml-2 text-xs text-[var(--db-text-muted)]">
                      {token.userName}
                    </span>
                  </li>
                ))}
              </ul>
            )}
          </section>
        </div>
      ) : null}
    </Modal>
  )
}
