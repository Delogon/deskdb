import { type FormEvent, useId, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import { useRetention, useRetentionPreview, useSetRetention } from '../lib/api/retention'
import { fill, useI18n } from '../lib/i18n'
import { Modal } from './Modal'

// M7-D14: the retention of a time series table. The person sees what the
// first run removes, that it is for good, and types the table's name.

const button =
  'inline-flex min-h-8 shrink-0 items-center gap-1.5 rounded-md px-2 text-sm text-[var(--db-text)] hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)] disabled:opacity-40'
const control =
  'mt-1 block w-full rounded-md border border-[var(--db-border)] bg-[var(--db-bg)] px-2.5 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]'

export function RetentionDialog({
  baseId,
  tableId,
  name,
  open,
  onClose,
}: {
  baseId: string
  tableId: string
  name: string
  open: boolean
  onClose: () => void
}) {
  const { t, locale } = useI18n()
  const id = useId()
  const current = useRetention(baseId, tableId, open)
  const set = useSetRetention(baseId, tableId)
  const [keepForever, setKeepForever] = useState<boolean>()
  const [days, setDays] = useState<string>()
  const [confirm, setConfirm] = useState('')
  const [error, setError] = useState<string>()

  const forever = keepForever ?? current.data?.days == null
  const daysText = days ?? (current.data?.days != null ? String(current.data.days) : '30')
  const parsed = Number(daysText)
  const valid = Number.isInteger(parsed) && parsed >= 1 && parsed <= 36500
  const preview = useRetentionPreview(
    baseId,
    tableId,
    open && !forever && valid ? parsed : undefined,
  )
  const unit = {
    day: t.retentionUnitDay,
    week: t.retentionUnitWeek,
    month: t.retentionUnitMonth,
    year: t.retentionUnitYear,
  }[current.data?.partitionWidth ?? 'month']
  const date = (value?: string) =>
    value ? new Intl.DateTimeFormat(locale, { dateStyle: 'medium' }).format(new Date(value)) : ''

  const save = async (event: FormEvent) => {
    event.preventDefault()
    setError(undefined)
    try {
      await set.mutateAsync(forever ? { days: null } : { days: parsed, confirm })
      onClose()
    } catch (err) {
      setError(describeError(err))
    }
  }

  return (
    <Modal
      open={open}
      onClose={onClose}
      closeLabel={t.close}
      title={fill(t.retentionTitle, { name })}
    >
      <form onSubmit={save} className="space-y-4">
        <p className="text-sm">{fill(t.retentionIntro, { unit })}</p>
        <label className="flex items-center gap-2 text-sm">
          <input
            type="checkbox"
            checked={forever}
            onChange={(event) => setKeepForever(event.target.checked)}
          />
          {t.retentionKeepForever}
        </label>
        {forever ? null : (
          <>
            <label htmlFor={`${id}-days`} className="block text-sm">
              {t.retentionDaysLabel}
              <input
                id={`${id}-days`}
                type="number"
                min={1}
                max={36500}
                className={control}
                value={daysText}
                onChange={(event) => setDays(event.target.value)}
              />
            </label>
            {preview.data ? (
              <p role="status" className="text-sm">
                {preview.data.partitions > 0
                  ? fill(t.retentionPreview, {
                      records: new Intl.NumberFormat(locale).format(preview.data.estimatedRecords),
                      partitions: preview.data.partitions,
                      from: date(preview.data.from),
                      to: date(preview.data.to),
                    })
                  : t.retentionPreviewNone}
              </p>
            ) : null}
            <p className="text-sm text-[var(--db-danger)]">{t.retentionWarning}</p>
            <label htmlFor={`${id}-confirm`} className="block text-sm">
              {fill(t.retentionConfirmLabel, { name })}
              <input
                id={`${id}-confirm`}
                className={control}
                value={confirm}
                onChange={(event) => setConfirm(event.target.value)}
                autoComplete="off"
              />
            </label>
          </>
        )}
        {current.data?.nextRunAt ? (
          <p className="text-xs text-[var(--db-text-muted)]">
            {fill(t.retentionNextRun, {
              when: new Intl.DateTimeFormat(locale, {
                dateStyle: 'medium',
                timeStyle: 'short',
              }).format(new Date(current.data.nextRunAt)),
            })}
          </p>
        ) : null}
        {error ? (
          <p role="alert" className="text-sm text-[var(--db-danger)]">
            {error}
          </p>
        ) : null}
        <div className="flex justify-end gap-2">
          <button type="button" className={button} onClick={onClose}>
            {t.cancel}
          </button>
          <button
            type="submit"
            className={`${button} bg-[var(--db-accent-soft)] font-medium`}
            disabled={set.isPending || (!forever && (!valid || confirm.trim() !== name))}
          >
            {t.save}
          </button>
        </div>
      </form>
    </Modal>
  )
}
