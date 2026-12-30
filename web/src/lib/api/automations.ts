// Automations of a base: their settings, test runs and run history.
// docs/AUTOMATIONS.md describes triggers, actions and references.
import { useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  type Automation,
  type AutomationAction,
  type AutomationHeader,
  type AutomationInput,
  type AutomationPatch,
  type AutomationRun,
  type AutomationRunStep,
  type AutomationTrigger,
  type AutomationValue,
  createAutomation,
  deleteAutomation,
  type Field,
  listAutomationRuns,
  listAutomations,
  queryRecords,
  rotateAutomationWebhook,
  testAutomation,
  updateAutomation,
} from './generated'
import { tableOptions } from './queries'

export type {
  Automation,
  AutomationAction,
  AutomationHeader,
  AutomationInput,
  AutomationPatch,
  AutomationRun,
  AutomationRunStep,
  AutomationTrigger,
  AutomationValue,
}

export type TriggerType = AutomationTrigger['type']
export type ActionType = AutomationAction['type']

/** The trigger types, in the order the builder offers them. */
export const TRIGGER_TYPES = [
  'record.created',
  'record.updated',
  'record.deleted',
  'form.submitted',
  'schedule',
  'webhook.received',
  'button.pressed',
] as const satisfies readonly TriggerType[]

/** The action types, in the order the builder offers them. */
export const ACTION_TYPES = [
  'record.create',
  'record.update',
  'record.delete',
  'email.send',
  'user.notify',
  'url.call',
] as const satisfies readonly ActionType[]

const automationKeys = {
  list: (baseId: string) => ['automations', baseId] as const,
  runs: (automationId: string) => ['automation-runs', automationId] as const,
}

/** The automations of a base. */
export function useAutomations(baseId: string, enabled: boolean) {
  return useQuery({
    queryKey: automationKeys.list(baseId),
    queryFn: async () => unwrap(listAutomations({ path: { baseId } })),
    enabled,
  })
}

/** Creates an automation. */
export function useCreateAutomation(baseId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (body: AutomationInput) =>
      unwrap(createAutomation({ path: { baseId }, body })),
    onSettled: () => void queryClient.invalidateQueries({ queryKey: automationKeys.list(baseId) }),
  })
}

/** Changes, deletes, tests or gives a new webhook URL to an automation. */
export function useManageAutomation(baseId: string) {
  const queryClient = useQueryClient()
  const settle = () => void queryClient.invalidateQueries({ queryKey: automationKeys.list(baseId) })
  return {
    update: useMutation({
      mutationFn: async ({ automationId, body }: { automationId: string; body: AutomationPatch }) =>
        unwrap(updateAutomation({ path: { automationId }, body })),
      onSettled: settle,
    }),
    remove: useMutation({
      mutationFn: async (automationId: string) =>
        unwrap(deleteAutomation({ path: { automationId } })),
      onSettled: settle,
    }),
    rotate: useMutation({
      mutationFn: async (automationId: string) =>
        unwrap(rotateAutomationWebhook({ path: { automationId } })),
      onSettled: settle,
    }),
    test: useMutation({
      mutationFn: async ({
        automationId,
        recordId,
        body,
      }: {
        automationId: string
        recordId?: string
        body?: unknown
      }): Promise<AutomationRun> =>
        unwrap(testAutomation({ path: { automationId }, body: { recordId, body } })),
      onSettled: (_data, _error, { automationId }) =>
        void queryClient.invalidateQueries({ queryKey: automationKeys.runs(automationId) }),
    }),
  }
}

/** The newest runs of an automation. It refreshes while open. */
export function useAutomationRuns(automationId: string | null) {
  return useQuery({
    queryKey: automationKeys.runs(automationId ?? ''),
    queryFn: async () =>
      unwrap(
        listAutomationRuns({ path: { automationId: automationId ?? '' }, query: { limit: 50 } }),
      ),
    enabled: automationId !== null,
    refetchInterval: 5000,
  })
}

/** The fields of the tables of a base, by table id, as far as they loaded. */
export function useBaseFields(tableIds: readonly string[], enabled: boolean) {
  const results = useQueries({
    queries: tableIds.map((id) => ({ ...tableOptions(id), enabled })),
  })
  const fields: Record<string, Field[]> = {}
  results.forEach((r, i) => {
    const id = tableIds[i]
    if (id && r.data) fields[id] = r.data.fields ?? []
  })
  return fields
}

/** The first records of a table, to pick the sample of a test run from. */
export function useSampleRecords(tableId: string | undefined) {
  return useQuery({
    queryKey: ['automation-samples', tableId ?? ''],
    queryFn: async () =>
      unwrap(queryRecords({ path: { tableId: tableId ?? '' }, body: { limit: 20 } })),
    enabled: tableId !== undefined,
  })
}
