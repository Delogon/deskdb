import { useQuery } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { useEffect, useId, useRef, useState } from 'react'
import { Button, type ButtonVariant } from '../../../components/ui'
import { describe as describeError, missing, unwrap } from '../../../lib/api/errors'
import {
  createRecords,
  getButtonPress,
  pressButton,
  updateRecords,
} from '../../../lib/api/generated'
import { getPage, pageKeys } from '../../../lib/api/pages'
import { useBaseOverview } from '../../../lib/api/queries'
import { fill, useI18n } from '../../../lib/i18n'
import { type PageMessages, usePageText } from '../../../locales/pages'
import { useConfirmation } from './buttonConfirm'
import { type BlockPage, useBlockPage } from './context'
import type { BlockProps } from './schema.gen'
import type { BlockComponentProps, VariableValues } from './types'

export const grows = true
/** The server says whether the viewer may press the button. */
export const hasData = true

/** The block's answer in the page's data (blocks.ButtonData). */
interface ButtonData {
  blocked?: string
  /** How many fields the stored button sets. */
  values?: number
  /** The fields among them that take a list. */
  lists?: string[]
  automation?: { name: string; owner: string }
}

type Props = BlockProps['button']
type Action = Props['action']

/** How long a run is watched before the button stops asking. */
const POLL_MS = 1000
const POLL_TIMES = 60

type State =
  | { kind: 'working' | 'queued' | 'running' | 'done' | 'slow' }
  | { kind: 'failed' | 'skipped' | 'why'; message: string }

const variableName = (value: unknown): string | undefined => {
  if (typeof value !== 'object' || value === null || !('var' in value)) return undefined
  return typeof value.var === 'string' ? value.var : undefined
}

/** A fixed value, or what its variable holds now. */
const resolve = (value: unknown, variables: VariableValues) => {
  const name = variableName(value)
  return name === undefined ? value : variables[name]
}

/** The values to write. Lists and single values take the form of their field. */
function writtenValues(action: Action, data: ButtonData, variables: VariableValues) {
  return Object.fromEntries(
    (action.values ?? []).map(({ fieldId, value }) => {
      let written = resolve(value, variables) ?? null
      if (data.lists?.includes(fieldId)) {
        if (written !== null && !Array.isArray(written)) written = [written]
      } else if (Array.isArray(written) && written.length === 1 && variableName(value)) {
        written = written[0]
      }
      return [fieldId, written]
    }),
  )
}

const needsRecord = (props: Props) =>
  Boolean(props.record) &&
  (props.action.type === 'update_record' ||
    props.action.type === 'run_automation' ||
    (props.action.type === 'open' && Boolean(props.action.openRecord)))

/** The table, page or view an open button leads to. Missing: not for this viewer. */
function useTarget(props: Props) {
  const { baseId } = useBlockPage()
  const action = props.action?.type === 'open' ? props.action : undefined
  const overview = useBaseOverview(action?.viewId || action?.openRecord ? baseId : undefined)
  const page = useQuery({
    queryKey: pageKeys.page(action?.pageId ?? ''),
    queryFn: () => getPage(action?.pageId ?? ''),
    enabled: Boolean(action?.pageId),
    retry: (failures, error) => !missing(error) && failures < 2,
  })
  const tables = overview.data?.tables ?? []
  if (action?.pageId) {
    return { loading: page.isLoading, page: page.data }
  }
  if (action?.viewId) {
    const table = tables.find((t) => t.views?.some((v) => v.id === action.viewId))
    return { loading: overview.isLoading, table, viewId: table ? action.viewId : undefined }
  }
  const table = tables.find((t) => t.id === props.tableId)
  return { loading: overview.isLoading, table, viewId: table?.views?.[0]?.id }
}

/** The variables that a press reads. */
function usedVariables(props: Props): string[] {
  const action = props.action
  if (!action) return []
  const values =
    action.type === 'create_record' || action.type === 'update_record' ? (action.values ?? []) : []
  return [
    needsRecord(props) ? props.record : undefined,
    action.type === 'set_variable' ? variableName(action.value) : undefined,
    ...values.map((v) => variableName(v.value)),
  ].filter((name) => name !== undefined)
}

/** Why the button cannot be pressed now, or undefined when it can. */
function reason(
  props: Props,
  data: ButtonData,
  variables: VariableValues,
  target: ReturnType<typeof useTarget>,
  text: PageMessages,
  loadingText: string,
  page: Pick<BlockPage, 'ignored' | 'stale'>,
): string | undefined {
  const action = props.action
  // A page narrowed for this viewer may have lost the action, or a value of
  // it. What is left is never written: it would be half of the change.
  if (!action || (action.values?.length ?? 0) < (data.values ?? 0)) return text.buttonUnavailable
  const blocked: Record<string, string> = {
    no_write: text.buttonNoWrite,
    unavailable: text.buttonUnavailable,
    read_only: text.buttonReadOnly,
    invalid: text.buttonBadValue,
    automation: text.buttonBadAutomation,
    automation_off: text.buttonAutomationOff,
  }
  if (data.blocked) return blocked[data.blocked] ?? text.buttonUnavailable
  const writes = action.type === 'create_record' || action.type === 'update_record'
  if (writes && !props.tableId) return text.buttonUnavailable
  // The server answers for the values as they are: until then nothing is known
  // about them.
  const used = usedVariables(props)
  if (page.stale && used.length) return loadingText
  const refused = used.find((name) => page.ignored?.includes(name))
  if (refused) return fill(text.buttonIgnoredValue, { name: refused })
  if (needsRecord(props) && !variables[props.record ?? '']) return text.buttonSelectRecord
  const unset = (action.values ?? [])
    .map((v) => variableName(v.value))
    .find((name) => name !== undefined && variables[name] === undefined)
  if (unset) return fill(text.buttonChooseValue, { name: unset })
  if (action.type === 'set_variable' && !action.variable) return text.buttonUnavailable
  if (action.type === 'open') {
    if (target.loading) return loadingText
    const found = action.pageId ? target.page : target.table
    if (!found || (action.openRecord && !props.record)) return text.buttonUnavailable
  }
  return undefined
}

const variants: Record<string, ButtonVariant> = { primary: 'primary', danger: 'danger' }

export default function ButtonBlock({
  block,
  props,
  result,
  variables,
  setVariable,
  refresh,
  canEdit,
}: BlockComponentProps<'button'>) {
  const { t } = useI18n()
  const text = usePageText()
  const navigate = useNavigate()
  const blockPage = useBlockPage()
  const { pageId } = blockPage
  const describe = useConfirmation(props)
  const target = useTarget(props)
  const data = (result ?? {}) as ButtonData
  const reasonId = useId()
  const recordId = props.record ? (variables[props.record] as string | undefined) : undefined
  // What happened belongs to the record it happened to.
  const [state, setState] = useState<State & { recordId?: string }>()
  const busy = useRef(false)
  const alive = useRef(true)
  useEffect(() => {
    alive.current = true
    return () => {
      alive.current = false
    }
  }, [])

  const why = reason(props, data, variables, target, text, t.loading, blockPage)
  // A viewer who may not see all that the button sets gets it without its label.
  const label = props.label || text.pageBlockButton
  const shown = state && state.recordId === recordId ? state : undefined
  const working = shown && ['working', 'queued', 'running'].includes(shown.kind)

  const show = (next: State) => alive.current && setState({ ...next, recordId })

  const watch = async () => {
    const path = { pageId, blockId: block.id }
    let run = await unwrap(pressButton({ path, body: { recordId } }))
    for (let i = 0; i < POLL_TIMES && alive.current; i++) {
      if (run.status !== 'queued' && run.status !== 'running') break
      show({ kind: run.status })
      await new Promise((done) => setTimeout(done, POLL_MS))
      run = await unwrap(getButtonPress({ path: { ...path, runId: run.runId } }))
    }
    if (run.status === 'failed' || run.status === 'skipped') {
      show({ kind: run.status, message: run.message ?? '' })
    } else show({ kind: run.status === 'succeeded' ? 'done' : 'slow' })
  }

  const act = async () => {
    const action = props.action
    const tableId = props.tableId ?? ''
    switch (action.type) {
      case 'create_record':
        await unwrap(
          createRecords({
            path: { tableId },
            body: { records: [{ values: writtenValues(action, data, variables) }] },
          }),
        )
        break
      case 'update_record':
        await unwrap(
          updateRecords({
            path: { tableId },
            body: {
              records: [{ id: recordId ?? '', values: writtenValues(action, data, variables) }],
            },
          }),
        )
        break
      case 'set_variable':
        setVariable(
          action.variable ?? '',
          resolve(action.value, variables),
          blockPage.unpicked?.has(variableName(action.value) ?? '') ?? false,
        )
        return
      case 'open': {
        if (target.page) {
          await navigate({
            to: '/bases/$baseId/pages/$pageId',
            params: { baseId: target.page.baseId, pageId: target.page.id },
          })
          return
        }
        const table = target.table
        if (!table) return
        const search = action.openRecord ? { record: recordId } : {}
        const params = { baseId: table.baseId, tableId: table.id }
        await (target.viewId
          ? navigate({
              to: '/bases/$baseId/tables/$tableId/views/$viewId',
              params: { ...params, viewId: target.viewId },
              search,
            })
          : navigate({ to: '/bases/$baseId/tables/$tableId', params, search }))
        return
      }
      case 'run_automation':
        await watch()
        refresh()
        return
    }
    refresh()
    show({ kind: 'done' })
  }

  const press = async () => {
    if (why) {
      // Without a pointer there is no tooltip: a press says why.
      show({ kind: 'why', message: why })
      return
    }
    if (busy.current) return
    busy.current = true
    try {
      const writes = props.action.type !== 'open' && props.action.type !== 'set_variable'
      // Anybody can write an address: what it set is named and asked about.
      const fromAddress =
        writes && usedVariables(props).some((name) => blockPage.unpicked?.has(name))
      if (props.confirm || props.style === 'danger' || fromAddress) {
        const question = props.confirm || fill(text.buttonConfirm, { label })
        const about = writes
          ? await describe(
              recordId,
              props.action.type === 'run_automation'
                ? {}
                : writtenValues(props.action, data, variables),
            )
          : []
        if (fromAddress) about.push(text.buttonConfirmFromAddress)
        if (!window.confirm([question, about.join('\n')].filter(Boolean).join('\n\n'))) return
      }
      if (writes) show({ kind: 'working' })
      await act()
    } catch (error) {
      show({ kind: 'failed', message: describeError(error) })
    } finally {
      busy.current = false
    }
  }

  const message = (): string => {
    switch (shown?.kind) {
      case 'working':
        return text.buttonWorking
      case 'queued':
        return text.buttonQueued
      case 'running':
        return text.buttonRunning
      case 'done':
        return text.buttonDone
      case 'slow':
        return text.buttonStillRunning
      case 'failed':
        return fill(text.buttonFailed, { message: shown.message })
      case 'skipped':
        return shown.message
      case 'why':
        // Gone once the reason is.
        return why ?? ''
      default:
        return ''
    }
  }

  return (
    <div className="flex min-h-12 flex-col items-start justify-center gap-1">
      <Button
        variant={variants[props.style ?? ''] ?? 'quiet'}
        aria-disabled={why || working ? true : undefined}
        aria-describedby={why ? reasonId : undefined}
        title={why}
        onClick={() => void press()}
        className="min-h-9 max-w-full justify-center break-words aria-disabled:cursor-not-allowed aria-disabled:opacity-50"
      >
        {label}
      </Button>
      {why ? (
        <span id={reasonId} className="sr-only">
          {why}
        </span>
      ) : null}
      <p
        role="status"
        className={`max-w-full break-words text-xs empty:hidden ${
          shown?.kind === 'failed' ? 'text-[var(--db-danger)]' : 'text-[var(--db-text-muted)]'
        }`}
      >
        {message()}
      </p>
      {canEdit && data.automation ? (
        <p className="max-w-full break-words text-xs text-[var(--db-text-muted)]">
          {fill(text.buttonRuns, data.automation)}
        </p>
      ) : null}
    </div>
  )
}
