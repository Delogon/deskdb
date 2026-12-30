// The built-in pages of a base. Only the lazily loaded dialog imports this.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, unwrap } from './errors'
import {
  type Choice,
  createPageFromTemplate as requestCreate,
  listPageTemplates as requestList,
} from './generated'
import { keys } from './keys'
import { healthKeys } from './tableHealth'

export type PageTemplate = Choice

/** The templates of a base, and whether the person may create tables for them. */
export function usePageTemplates(baseId: string, language: string) {
  return useQuery({
    queryKey: ['page-templates', baseId, language],
    queryFn: () => unwrap(requestList({ path: { baseId }, query: { language } })),
    // The tables change under it: read them again each time it is opened.
    gcTime: 0,
    // A refusal stays one: show it at once.
    retry: (failures, error) =>
      failures < 2 && !(error instanceof ApiError && error.status >= 400 && error.status < 500),
  })
}

/** Makes a draft from a template, with the tables that are missing. */
export function useCreateFromTemplate(baseId: string, language: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (template: PageTemplate) =>
      unwrap(
        requestCreate({
          path: { baseId, templateId: template.id },
          body: { access: 'draft', createTables: template.creates.length > 0, language },
        }),
      ),
    onSuccess: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: ['page-list', baseId] }),
        queryClient.invalidateQueries({ queryKey: keys.tables(baseId) }),
        // The page takes its suggestion away.
        queryClient.invalidateQueries({ queryKey: healthKeys.base(baseId) }),
      ]),
  })
}
