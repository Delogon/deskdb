// A control that sets one page variable. Which control, the type of the
// variable says. Several blocks can set the same variable.
import { getSelectOptions } from '@deskdb/grid'
import { useEffect, useId, useRef, useState } from 'react'
import { RecordFinder } from '../../../components/RecordFinder'
import { Select, TextInput } from '../../../components/ui'
import type { PageVariable } from '../../../lib/api/pages'
import { useBase, useTable, useWorkspaceMembers } from '../../../lib/api/queries'
import { fill, useI18n } from '../../../lib/i18n'
import { usePageText } from '../../../locales/pages'
import {
  type DateRange,
  presetOf,
  presetRange,
  type RangePreset,
  rangePresets,
} from '../dateRanges'
import { RecordChip } from '../RecordChip'
import { useBlockPage } from './context'
import { primaryField } from './recordLabel'
import type { BlockComponentProps } from './types'

export const grows = true

interface ControlProps {
  variable: PageVariable
  id: string
  label: string
  /** As chosen: a person may be "me". */
  value: unknown
  today: string
  set: (value: unknown, typing?: boolean) => void
}

export default function FilterBlock({ props, variables, setVariable }: BlockComponentProps) {
  const text = usePageText()
  const id = useId()
  const { declared, chosen } = useBlockPage()
  const name = typeof props.variable === 'string' ? props.variable : ''
  const variable = declared.find((candidate) => candidate.name === name)
  if (!variable) return <Muted>{text.pageNotAvailable}</Muted>
  const kinds: Record<string, string> = {
    select: text.pageFilterChoice,
    person: text.pageFilterPerson,
    dateRange: text.pageFilterDate,
    text: text.pageFilterSearch,
    checkbox: text.pageFilterCheckbox,
    record: text.pageFilterRecord,
  }
  const control: ControlProps = {
    variable,
    id,
    label:
      typeof props.label === 'string' && props.label ? props.label : (kinds[variable.type] ?? name),
    value: chosen[name],
    today: String(variables.today ?? ''),
    set: (value, typing) =>
      typing ? setVariable(name, value, false, true) : setVariable(name, value),
  }
  switch (variable.type) {
    case 'select':
      return <SelectControl {...control} custom={Boolean(props.label)} />
    case 'person':
      return <PersonControl {...control} />
    case 'dateRange':
      return <RangeControl {...control} />
    case 'text':
      return <TextControl {...control} />
    case 'checkbox':
      return <CheckboxControl {...control} />
    case 'record':
      return <RecordControl {...control} custom={Boolean(props.label)} />
    default:
      return <Muted>{text.pageNotAvailable}</Muted>
  }
}

function Muted({ children }: { children: string }) {
  return (
    <p className="flex min-h-12 items-center text-sm text-[var(--db-text-muted)]">{children}</p>
  )
}

/** The label beside its control, below it when there is no room. */
function Row({ id, label, children }: { id: string; label: string; children: React.ReactNode }) {
  return (
    <div className="flex min-h-12 flex-wrap items-center gap-x-2 gap-y-1">
      <label htmlFor={id} className="min-w-0 break-words text-sm font-medium">
        {label}
      </label>
      <div className="flex min-w-40 flex-1 flex-wrap items-center gap-2">{children}</div>
    </div>
  )
}

function SelectControl({ variable, id, label, value, set, custom }: ControlProps & Custom) {
  const { t } = useI18n()
  const text = usePageText()
  const table = useTable(variable.tableId)
  const field = table.data?.fields?.find((candidate) => candidate.id === variable.fieldId)
  if (!field) return <Muted>{table.isLoading ? t.loading : text.pageNotAvailable}</Muted>
  const several = Array.isArray(value)
  const name = custom ? label : field.name
  return (
    <Row id={id} label={name}>
      <Select
        id={id}
        value={several ? '*' : typeof value === 'string' ? value : ''}
        onChange={(event) => set(event.target.value || undefined)}
      >
        <option value="">{text.pageFilterAny}</option>
        {several ? <option value="*">{text.pageFilterSeveral}</option> : null}
        {getSelectOptions(field.options as Record<string, unknown>).map((option) => (
          <option key={option.id} value={option.id}>
            {option.name}
          </option>
        ))}
      </Select>
    </Row>
  )
}

interface Custom {
  /** The block has a label of its own. */
  custom: boolean
}

function PersonControl({ id, label, value, set }: ControlProps) {
  const text = usePageText()
  const { baseId } = useBlockPage()
  const base = useBase(baseId)
  const members = useWorkspaceMembers(base.data?.workspaceId).data ?? []
  return (
    <Row id={id} label={label}>
      <Select
        id={id}
        value={typeof value === 'string' ? value : ''}
        onChange={(event) => set(event.target.value || undefined)}
      >
        <option value="">{text.pageFilterAny}</option>
        <option value="me">{text.pageFilterMe}</option>
        {members.map((member) => (
          <option key={member.id} value={member.id}>
            {member.name || member.email}
          </option>
        ))}
      </Select>
    </Row>
  )
}

function CheckboxControl({ id, label, value, set }: ControlProps) {
  const text = usePageText()
  return (
    <Row id={id} label={label}>
      <Select
        id={id}
        value={typeof value === 'boolean' ? String(value) : ''}
        onChange={(event) => set(event.target.value ? event.target.value === 'true' : undefined)}
      >
        <option value="">{text.pageFilterAny}</option>
        <option value="true">{text.pageFilterYes}</option>
        <option value="false">{text.pageFilterNo}</option>
      </Select>
    </Row>
  )
}

function RangeControl({ id, label, value, today, set }: ControlProps) {
  const text = usePageText()
  const range = (value ?? {}) as DateRange
  const preset = value ? presetOf(range, today) : undefined
  // Chosen "custom" shows the two dates, also while both are empty.
  const [custom, setCustom] = useState(false)
  const typing = useTyping()
  const showDates = custom || Boolean(value && !preset)
  const names: Record<RangePreset, string> = {
    today: text.pageRangeToday,
    week: text.pageRangeWeek,
    month: text.pageRangeMonth,
    thisMonth: text.pageRangeThisMonth,
    lastMonth: text.pageRangeLastMonth,
    year: text.pageRangeYear,
  }
  const end = (key: 'from' | 'to', name: string) => (
    <TextInput
      type="date"
      aria-label={`${label}: ${name}`}
      className="!w-auto min-w-36 flex-1"
      value={range[key] ?? ''}
      onFocus={typing.start}
      onChange={(event) => {
        const next = { ...range, [key]: event.target.value || undefined }
        setCustom(true)
        set(next.from || next.to ? next : undefined, typing.goesOn())
      }}
    />
  )
  return (
    <Row id={id} label={label}>
      <Select
        id={id}
        className="min-w-0 flex-1"
        value={showDates ? 'custom' : (preset ?? '')}
        onChange={(event) => {
          const chosen = event.target.value
          setCustom(chosen === 'custom')
          if (chosen !== 'custom') {
            set(chosen ? presetRange(chosen as RangePreset, today) : undefined)
          }
        }}
      >
        <option value="">{text.pageFilterAny}</option>
        {rangePresets.map((key) => (
          <option key={key} value={key}>
            {names[key]}
          </option>
        ))}
        <option value="custom">{text.pageRangeCustom}</option>
      </Select>
      {showDates ? (
        <>
          {end('from', text.pageFilterFrom)}
          {end('to', text.pageFilterTo)}
        </>
      ) : null}
    </Row>
  )
}

const typingPause = 300

/**
 * The first value typed since the control got the focus is a step of the
 * history; the ones after it replace it. Answers for the value being written.
 */
function useTyping() {
  const running = useRef(false)
  return {
    goesOn: () => {
      const was = running.current
      running.current = true
      return was
    },
    start: () => {
      running.current = false
    },
  }
}

function TextControl({ id, label, value, set }: ControlProps) {
  const text = usePageText()
  const current = typeof value === 'string' ? value : ''
  const [draft, setDraft] = useState(current)
  const typing = useTyping()
  const [seen, setSeen] = useState(current)
  // Another block or the address changed the variable.
  if (current !== seen) {
    setSeen(current)
    setDraft(current)
  }
  // biome-ignore lint/correctness/useExhaustiveDependencies: only typing writes
  useEffect(() => {
    if (draft === current) return
    const timer = setTimeout(() => set(draft || undefined, typing.goesOn()), typingPause)
    return () => clearTimeout(timer)
  }, [draft])
  return (
    <Row id={id} label={label}>
      <TextInput
        id={id}
        type="search"
        value={draft}
        placeholder={text.pageFilterAny}
        onFocus={typing.start}
        onChange={(event) => setDraft(event.target.value)}
      />
    </Row>
  )
}

function RecordControl({ variable, id, label, value, set, custom }: ControlProps & Custom) {
  const { t } = useI18n()
  const text = usePageText()
  const query = useTable(variable.tableId)
  const box = useRef<HTMLFieldSetElement>(null)
  const table = query.data
  if (!table) return <Muted>{query.isLoading ? t.loading : text.pageNotAvailable}</Muted>
  const name = custom ? label : table.name
  return (
    <fieldset
      ref={box}
      aria-labelledby={id}
      className="flex min-h-12 min-w-0 flex-wrap items-center gap-2"
    >
      <span id={id} className="text-sm font-medium">
        {name}
      </span>
      {typeof value === 'string' && value ? (
        <RecordChip
          table={table}
          recordId={value}
          onRemove={() => {
            // The chip goes: the focus moves to where another is chosen.
            box.current?.querySelector('input')?.focus()
            set(undefined)
          }}
        />
      ) : (
        <span className="text-sm text-[var(--db-text-muted)]">{text.pageFilterAny}</span>
      )}
      <RecordFinder
        tableId={table.id}
        primaryId={primaryField(table)?.id}
        label={fill(`${text.pageFilterSearch}: {name}`, { name })}
        onPick={(record) => set(record.id)}
      />
    </fieldset>
  )
}
