// Search by meaning: the embedding of a field (M7-D12).
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  disableFieldEmbedding,
  type EmbeddingStatus,
  enableFieldEmbedding,
  estimateFieldEmbedding,
  getFieldEmbedding,
  pauseFieldEmbedding,
  resumeFieldEmbedding,
} from './generated'

export const embeddingKeys = {
  status: (fieldId: string) => ['field-embedding', fieldId] as const,
  estimate: (fieldId: string) => ['field-embedding-estimate', fieldId] as const,
}

/** Whether a field is or can be searchable by meaning, and how far it is. */
export function useFieldEmbedding(fieldId: string | undefined) {
  return useQuery({
    queryKey: embeddingKeys.status(fieldId ?? ''),
    enabled: Boolean(fieldId),
    queryFn: async () => unwrap(getFieldEmbedding({ path: { fieldId: fieldId ?? '' } })),
    // While vectors are being made the progress is read again.
    refetchInterval: (query) => {
      const data = query.state.data as EmbeddingStatus | undefined
      return data?.state === 'backfilling' || (data?.replacing && !data.replacing.pausedReason)
        ? 3000
        : false
    },
  })
}

/** What switching it on sends and costs, with the consent text. */
export function useFieldEmbeddingEstimate(fieldId: string | undefined, enabled: boolean) {
  return useQuery({
    queryKey: embeddingKeys.estimate(fieldId ?? ''),
    enabled: enabled && Boolean(fieldId),
    queryFn: async () => unwrap(estimateFieldEmbedding({ path: { fieldId: fieldId ?? '' } })),
  })
}

function useRefresh(fieldId: string) {
  const queryClient = useQueryClient()
  return () => {
    void queryClient.invalidateQueries({ queryKey: embeddingKeys.status(fieldId) })
    void queryClient.invalidateQueries({ queryKey: embeddingKeys.estimate(fieldId) })
    void queryClient.invalidateQueries({ queryKey: ['table-health'] })
  }
}

export type EmbeddingAction =
  | { kind: 'enable'; personalConfirmed: boolean }
  | { kind: 'disable' }
  | { kind: 'pause' }
  | { kind: 'resume' }

/** Switches search by meaning on (or embeds again), off, pauses or resumes it. */
export function useChangeFieldEmbedding(fieldId: string) {
  const refresh = useRefresh(fieldId)
  return useMutation({
    mutationFn: async (action: EmbeddingAction) => {
      const path = { fieldId }
      switch (action.kind) {
        case 'enable':
          return unwrap(
            enableFieldEmbedding({
              path,
              body: { consent: true, personalConfirmed: action.personalConfirmed },
            }),
          )
        case 'disable':
          await unwrap(disableFieldEmbedding({ path }))
          return null
        case 'pause':
          return unwrap(pauseFieldEmbedding({ path }))
        case 'resume':
          return unwrap(resumeFieldEmbedding({ path }))
      }
    },
    onSuccess: refresh,
  })
}
