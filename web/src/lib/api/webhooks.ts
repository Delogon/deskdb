// Webhooks of a base: their settings, signing secrets and delivery log.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { unwrap } from './errors'
import {
  createWebhook,
  deleteWebhook,
  getWebhookDelivery,
  listWebhookDeliveries,
  listWebhooks,
  redeliverWebhookDelivery,
  rotateWebhookSecret,
  updateWebhook,
  type Webhook,
  type WebhookCreate,
  type WebhookDelivery,
  type WebhookDeliveryDetail,
  type WebhookSecret,
  type WebhookUpdate,
} from './generated'

export type {
  Webhook,
  WebhookCreate,
  WebhookDelivery,
  WebhookDeliveryDetail,
  WebhookSecret,
  WebhookUpdate,
}

/** The events a webhook can send, in the order the app lists them. */
export const WEBHOOK_EVENTS = [
  'record.created',
  'record.updated',
  'record.deleted',
  'table.changed',
  'field.changed',
  'view.changed',
] as const satisfies readonly WebhookCreate['events'][number][]

export type WebhookEvent = (typeof WEBHOOK_EVENTS)[number]

const webhookKeys = {
  list: (baseId: string) => ['webhooks', baseId] as const,
  deliveries: (webhookId: string) => ['webhook-deliveries', webhookId] as const,
  delivery: (webhookId: string, deliveryId: string) =>
    ['webhook-delivery', webhookId, deliveryId] as const,
}

/** The webhooks of a base. */
export function useWebhooks(baseId: string, enabled: boolean) {
  return useQuery({
    queryKey: webhookKeys.list(baseId),
    queryFn: async () => unwrap(listWebhooks({ path: { baseId } })),
    enabled,
  })
}

/** Creates a webhook. The answer holds its signing secret, shown once. */
export function useCreateWebhook(baseId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (body: WebhookCreate) => unwrap(createWebhook({ path: { baseId }, body })),
    onSettled: () => void queryClient.invalidateQueries({ queryKey: webhookKeys.list(baseId) }),
  })
}

/** Changes, rotates the secret of, or deletes a webhook of a base. */
export function useManageWebhook(baseId: string) {
  const queryClient = useQueryClient()
  const settle = () => void queryClient.invalidateQueries({ queryKey: webhookKeys.list(baseId) })
  return {
    update: useMutation({
      mutationFn: async ({ webhookId, body }: { webhookId: string; body: WebhookUpdate }) =>
        unwrap(updateWebhook({ path: { webhookId }, body })),
      onSettled: settle,
    }),
    rotate: useMutation({
      mutationFn: async (webhookId: string): Promise<WebhookSecret> =>
        unwrap(rotateWebhookSecret({ path: { webhookId } })),
      onSettled: settle,
    }),
    remove: useMutation({
      mutationFn: async (webhookId: string) => unwrap(deleteWebhook({ path: { webhookId } })),
      onSettled: settle,
    }),
  }
}

/** The newest page of a webhook's delivery log. It refreshes while open. */
export function useWebhookDeliveries(webhookId: string | null) {
  return useQuery({
    queryKey: webhookKeys.deliveries(webhookId ?? ''),
    queryFn: async () => unwrap(listWebhookDeliveries({ path: { webhookId: webhookId ?? '' } })),
    enabled: webhookId !== null,
    refetchInterval: 5000,
  })
}

/** One delivery with its body and attempts. */
export function useWebhookDelivery(webhookId: string, deliveryId: string | null) {
  return useQuery({
    queryKey: webhookKeys.delivery(webhookId, deliveryId ?? ''),
    queryFn: async () =>
      unwrap(getWebhookDelivery({ path: { webhookId, deliveryId: deliveryId ?? '' } })),
    enabled: deliveryId !== null,
    refetchInterval: 5000,
  })
}

/** Sends a finished delivery once more. */
export function useRedeliverWebhook(webhookId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (deliveryId: string) =>
      unwrap(redeliverWebhookDelivery({ path: { webhookId, deliveryId } })),
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: webhookKeys.deliveries(webhookId) })
      void queryClient.invalidateQueries({ queryKey: ['webhook-delivery', webhookId] })
    },
  })
}
