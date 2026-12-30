// M8-P17: a relation suggestion in table health, and the dialog that previews
// and applies it through the field conversion.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link2 } from 'lucide-react'
import { type ReactNode, useId, useState } from 'react'
import { describe as describeError, unwrap } from '../lib/api/errors'
import { confirmFieldConversion, previewFieldConversion } from '../lib/api/generated'
import type { FindingView } from '../lib/api/tableHealth'
import { fill } from '../lib/i18n'
import { useSuggestionText } from '../locales/suggestions'
import { Modal } from './Modal'
import { Button } from './ui'

type Props = {
  finding: FindingView
  canAct: boolean
  pending: boolean
  onDismiss?: (f: FindingView) => void
  /** Buttons shown beside "Review", also when the person may not review. */
  actions?: ReactNode
}

export default function RelationFinding({ finding, canAct, pending, onDismiss, actions }: Props) {
  const text = useSuggestionText()
  const [open, setOpen] = useState(false)
  const ev = finding.evidence as Record<string, string | number>
  const lookup = finding.kind === 'links.lookup_candidate'
  const field = finding.fields?.[0]
  const values = {
    ...ev,
    field: field?.name ?? '',
    target: ev.targetTableName ?? '',
    key: (lookup ? ev.targetFieldName : ev.keyFieldName) ?? '',
    link: ev.linkFieldName ?? '',
  }
  return (
    <li
      className={`rounded-lg border border-[var(--db-border-subtle)] bg-[var(--db-surface)] px-3 py-2 text-sm ${
        finding.dismissed ? 'opacity-60' : ''
      }`}
    >
      <div className="flex items-start gap-2">
        <Link2 aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0" />
        <div className="min-w-0 flex-1">
          <p className="font-medium">
            {fill(lookup ? text.relationLookupTitle : text.relationReferenceTitle, values)}
          </p>
          <p className="mt-0.5">
            {fill(lookup ? text.relationLookupBody : text.relationReferenceBody, values)}{' '}
            {!lookup && Number(ev.unmatched) > 0
              ? fill(text.relationReferenceUnmatched, { count: Number(ev.unmatched) })
              : null}
          </p>
          {(canAct && field) || actions ? (
            <div className="mt-2 flex flex-wrap gap-2">
              {canAct && field ? (
                <Button onClick={() => setOpen(true)}>{text.relationReview}</Button>
              ) : null}
              {canAct && !finding.dismissed && onDismiss ? (
                <Button variant="quiet" disabled={pending} onClick={() => onDismiss(finding)}>
                  {text.relationDismiss}
                </Button>
              ) : null}
              {actions}
            </div>
          ) : null}
        </div>
      </div>
      {open && field ? (
        <RelationDialog
          fieldId={field.id}
          lookup={lookup}
          evidence={ev}
          values={values}
          onClose={() => setOpen(false)}
        />
      ) : null}
    </li>
  )
}

function RelationDialog({
  fieldId,
  lookup,
  evidence,
  values,
  onClose,
}: {
  fieldId: string
  lookup: boolean
  evidence: Record<string, string | number>
  values: Record<string, string | number>
  onClose: () => void
}) {
  const text = useSuggestionText()
  const queryClient = useQueryClient()
  const name = useId()
  const [unmatched, setUnmatched] = useState<'create' | 'empty'>('empty')
  const type = lookup ? 'lookup' : 'link'
  const options = lookup
    ? { linkFieldId: evidence.linkFieldId, targetFieldId: evidence.targetFieldId }
    : {
        targetTableId: evidence.targetTableId,
        keyFieldId: evidence.keyFieldId,
        separated: Boolean(evidence.list),
      }
  const preview = useQuery({
    queryKey: ['relation-preview', fieldId, options],
    queryFn: () => unwrap(previewFieldConversion({ path: { fieldId }, body: { type, options } })),
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
  })
  const confirm = useMutation({
    mutationFn: (token: string) =>
      unwrap(
        confirmFieldConversion({
          path: { fieldId },
          body: { type, options: lookup ? options : { ...options, unmatched }, token },
        }),
      ),
    // Closed first: the preview must not be asked again of the converted field.
    onSuccess: () => {
      onClose()
      void queryClient.invalidateQueries()
    },
    // A stale preview is counted again, so the next click applies to what is shown.
    onError: () => void preview.refetch(),
  })
  const data = preview.data
  const link = data?.link
  const listed = link?.unmatched ?? []
  const error = preview.error ?? confirm.error

  return (
    <Modal
      open
      onClose={onClose}
      title={fill(lookup ? text.relationLookupDialogTitle : text.relationLinkTitle, values)}
      closeLabel={text.relationClose}
      maxWidthClass="max-w-lg"
    >
      <div className="space-y-3 text-sm">
        {preview.isPending ? <p role="status">{text.relationLoading}</p> : null}
        {data && link ? (
          <>
            <p>
              {fill(text.relationLinkCounts, {
                matched: link.matchedValues,
                unmatched: link.unmatchedValues,
                rows: data.lossyRows,
              })}
            </p>
            {link.unmatchedValues > 0 ? (
              <>
                {link.personal ? <p>{text.relationPersonal}</p> : null}
                {listed.length > 0 ? (
                  <div>
                    <p className="font-medium">{text.relationUnmatchedList}</p>
                    <ul className="mt-1 max-h-40 list-disc overflow-auto pl-5 break-words">
                      {listed.map((v) => (
                        <li key={v}>{v}</li>
                      ))}
                    </ul>
                    {link.unmatchedValues > listed.length ? (
                      <p className="text-[var(--db-text-muted)]">
                        {fill(text.relationMore, { count: link.unmatchedValues - listed.length })}
                      </p>
                    ) : null}
                  </div>
                ) : null}
                <fieldset className="space-y-1">
                  <legend className="font-medium">{text.relationChoice}</legend>
                  <label className="flex items-center gap-2">
                    <input
                      type="radio"
                      name={name}
                      checked={unmatched === 'empty'}
                      onChange={() => setUnmatched('empty')}
                    />
                    {text.relationEmpty}
                  </label>
                  {link.newRecords > 0 ? (
                    <label className="flex items-center gap-2">
                      <input
                        type="radio"
                        name={name}
                        disabled={Boolean(link.createBlockedReason)}
                        checked={unmatched === 'create'}
                        onChange={() => setUnmatched('create')}
                      />
                      {fill(text.relationCreate, {
                        count: link.newRecords,
                        target: link.targetTableName,
                      })}
                    </label>
                  ) : null}
                  {link.createBlockedReason ? (
                    <p className="text-[var(--db-text-muted)]">{link.createBlockedReason}</p>
                  ) : null}
                  {link.newRecords < link.unmatchedValues ? (
                    <p className="text-[var(--db-text-muted)]">{text.relationShared}</p>
                  ) : null}
                </fieldset>
              </>
            ) : null}
          </>
        ) : null}
        {data && lookup ? (
          <>
            <p>
              {fill(text.relationLookupCounts, {
                equal: data.convertedRows,
                different: data.lossyRows,
                empty: data.emptyRows,
              })}
            </p>
            {data.lossyRows > 0 ? <p>{text.relationLookupDiffers}</p> : null}
            <ul className="list-disc pl-5 break-words">
              {(data.samples ?? []).map((s) => (
                <li key={s.recordId}>
                  {fill(text.relationLookupSample, {
                    before: s.before || text.relationNothing,
                    after: s.after || text.relationNothing,
                  })}
                </li>
              ))}
            </ul>
          </>
        ) : null}
        {data ? (
          <p className="text-[var(--db-text-muted)]">{fill(text.relationKept, values)}</p>
        ) : null}
        {data?.background ? <p>{text.relationBackground}</p> : null}
        {data?.blockedReason ? (
          <p role="alert" className="text-[var(--db-danger)]">
            {data.blockedReason}
          </p>
        ) : null}
        {error ? (
          <p role="alert" className="text-[var(--db-danger)]">
            {describeError(error)}
          </p>
        ) : null}
        <div className="flex justify-end gap-2">
          <Button variant="secondary" onClick={onClose}>
            {text.relationCancel}
          </Button>
          <Button
            disabled={
              !data || Boolean(data.blockedReason) || confirm.isPending || preview.isFetching
            }
            onClick={() => data && confirm.mutate(data.token)}
          >
            {lookup ? text.relationMakeLookup : text.relationMakeLink}
          </Button>
        </div>
      </div>
    </Modal>
  )
}
