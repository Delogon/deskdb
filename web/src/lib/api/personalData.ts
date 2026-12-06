// Personal data: the page of a base, the marks and the permission (M6-A19).
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  getField,
  getPersonalData,
  getPersonalDataImpact,
  getTable,
  setBaseMemberPersonalData,
  setMemberPersonalData,
  setTablePersonalData,
  updateField,
} from './generated'

export const personalKeys = {
  page: (baseId: string) => ['personal-data', baseId] as const,
  impact: (baseId: string) => ['personal-data-impact', baseId] as const,
  field: (fieldId: string) => ['personal-data-field', fieldId] as const,
}

/** The personal data page of a base: marks, suggestions, members and tokens. */
export function usePersonalDataPage(baseId: string | undefined, enabled = true) {
  return useQuery({
    queryKey: personalKeys.page(baseId ?? ''),
    enabled: enabled && Boolean(baseId),
    queryFn: async () => unwrap(getPersonalData({ path: { baseId: baseId ?? '' } })),
  })
}

/** How many members stop seeing personal data when something is marked. */
export function usePersonalImpact(baseId: string | undefined, enabled = true) {
  return useQuery({
    queryKey: personalKeys.impact(baseId ?? ''),
    enabled: enabled && Boolean(baseId),
    queryFn: async () => unwrap(getPersonalDataImpact({ path: { baseId: baseId ?? '' } })),
  })
}

/**
 * How many distinct values a text-like field holds (counted up to a limit), for
 * the warning that a pseudonym on a field with few of them shows the
 * distribution (M6-A20).
 */
export function usePersonalDistinct(baseId: string | undefined, fieldId: string, enabled = true) {
  return useQuery({
    queryKey: ['personal-data-impact', baseId ?? '', 'distinct', fieldId],
    enabled: enabled && Boolean(baseId),
    queryFn: async () =>
      unwrap(getPersonalDataImpact({ path: { baseId: baseId ?? '' }, query: { fieldId } })),
  })
}

/** A field and its table's base, for the control in the field settings. */
export function usePersonalFieldState(fieldId: string | undefined, tableId: string | undefined) {
  return useQuery({
    queryKey: personalKeys.field(fieldId ?? ''),
    enabled: Boolean(fieldId && tableId),
    queryFn: async () => {
      const [field, table] = await Promise.all([
        unwrap(getField({ path: { fieldId: fieldId ?? '' } })),
        unwrap(getTable({ path: { tableId: tableId ?? '' } })),
      ])
      return { field, baseId: table.baseId }
    },
  })
}

/** Everything that shows personal data or the marks is read again. */
function useRefreshPersonal() {
  const queryClient = useQueryClient()
  return () => {
    for (const key of [
      'personal-data',
      'personal-data-impact',
      'personal-data-field',
      'table',
      'tables',
      'fields',
      'records',
      'members',
      'permissions',
      'session',
    ]) {
      void queryClient.invalidateQueries({ queryKey: [key] })
    }
  }
}

export type PersonalHandlingChoice = 'hidden' | 'masked' | 'pseudonym'

export type PersonalFieldChange =
  | { personalData: boolean }
  | { notPersonal: boolean }
  | { personalHandling: PersonalHandlingChoice }

/** Marks a field as personal data, takes the mark off, or sets the exception. */
export function useChangeFieldPersonal(fieldId: string) {
  const refresh = useRefreshPersonal()
  return useMutation({
    mutationFn: async (change: PersonalFieldChange) =>
      unwrap(updateField({ path: { fieldId }, body: change })),
    onSettled: refresh,
  })
}

/** Marks a table as personal data as a whole, or takes the mark off. */
export function useChangeTablePersonal() {
  const refresh = useRefreshPersonal()
  return useMutation({
    mutationFn: async (input: { tableId: string; personalData: boolean }) =>
      unwrap(
        setTablePersonalData({
          path: { tableId: input.tableId },
          body: { personalData: input.personalData },
        }),
      ),
    onSettled: refresh,
  })
}

/** Gives a member the permission to see personal data in a workspace, or takes it away. */
export function useChangeMemberPersonal(workspaceId: string | undefined) {
  const refresh = useRefreshPersonal()
  return useMutation({
    mutationFn: async (input: { userId: string; personalData: boolean }) =>
      unwrap(
        setMemberPersonalData({
          path: { workspaceId: workspaceId ?? '', userId: input.userId },
          body: { personalData: input.personalData },
        }),
      ),
    onSettled: refresh,
  })
}

/** Says in one base whether a member may see personal data; null follows the workspace. */
export function useChangeBaseMemberPersonal(baseId: string) {
  const refresh = useRefreshPersonal()
  return useMutation({
    mutationFn: async (input: { userId: string; personalData: boolean | null }) =>
      unwrap(
        setBaseMemberPersonalData({
          path: { baseId, userId: input.userId },
          body: { personalData: input.personalData },
        }),
      ),
    onSettled: refresh,
  })
}
