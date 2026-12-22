import type { SaveWebhook, Webhook, WebhookDelivery, WebhookDeliveriesResp, WebhookWithSecret } from './api'
import { client } from './client'

export type { SaveWebhook, Webhook, WebhookDelivery, WebhookDeliveriesResp, WebhookWithSecret }

/** Deliveries read at a time. */
const DELIVERY_PAGE = 20

/** The webhooks of a project, managed by the managers in the web app only. */
export const webhooksApi = {
  list: async (projectUID: string) => (await client.projects.listWebhooks(projectUID)).data,
  /** Creates a webhook, the secret in the result is returned only once. */
  create: async (projectUID: string, data: SaveWebhook) => (await client.projects.createWebhook(projectUID, data)).data,
  /** Saves the configuration; enabled false pauses the webhook and true resumes it from where it stopped. */
  update: async (projectUID: string, webhookUID: string, data: SaveWebhook) => (await client.projects.updateWebhook(projectUID, webhookUID, data)).data,
  remove: async (projectUID: string, webhookUID: string) => {
    await client.projects.deleteWebhook(projectUID, webhookUID)
  },
  /** Replaces the secret, the old one stops working at once and the new one is returned only once. */
  regenerateSecret: async (projectUID: string, webhookUID: string) => (await client.projects.regenerateWebhookSecret(projectUID, webhookUID)).data,
  /** Enables the webhook, clears its failures and delivers at once; skipBacklog continues from the current position. */
  resume: async (projectUID: string, webhookUID: string, skipBacklog: boolean) =>
    (await client.projects.resumeWebhook(projectUID, webhookUID, { skipBacklog })).data,
  /** Sends a signed ping request and returns its delivery. */
  test: async (projectUID: string, webhookUID: string) => (await client.projects.testWebhook(projectUID, webhookUID)).data,
  /** Lists the deliveries older than the cursor, the newest first, without the response bodies. */
  deliveries: async (projectUID: string, webhookUID: string, cursor = 0) =>
    (await client.projects.listWebhookDeliveries(projectUID, webhookUID, { cursor, limit: DELIVERY_PAGE })).data,
  /** Reads a delivery with its response body. */
  delivery: async (projectUID: string, webhookUID: string, deliveryID: number) =>
    (await client.projects.getWebhookDelivery(projectUID, webhookUID, deliveryID)).data,
  /** Sends the event of the delivery again as a new manual delivery. */
  retry: async (projectUID: string, webhookUID: string, deliveryID: number) =>
    (await client.projects.retryWebhookDelivery(projectUID, webhookUID, deliveryID)).data,
}
