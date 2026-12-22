import type { WebhookDelivery } from '@/api/webhooks'
import type { WebhookStatus } from '@/utils/webhooks'

type Translate = (key: string, named?: Record<string, unknown>) => string

/** Returns the name of an event type, the type itself if unknown. */
export function eventTypeLabel(t: Translate, type: string): string {
  switch (type) {
    case 'record.created':
      return t('webhookPage.events.recordCreated')
    case 'record.updated':
      return t('webhookPage.events.recordUpdated')
    case 'record.deleted':
      return t('webhookPage.events.recordDeleted')
    case 'comment.created':
      return t('webhookPage.events.commentCreated')
    case 'comment.updated':
      return t('webhookPage.events.commentUpdated')
    case 'comment.deleted':
      return t('webhookPage.events.commentDeleted')
    case 'table.deleted':
      return t('webhookPage.events.tableDeleted')
    case 'attention.resolved':
      return t('webhookPage.events.attentionResolved')
    case 'record.action':
      return t('webhookPage.events.recordAction')
    case 'ping':
      return t('webhookPage.events.ping')
    default:
      return type
  }
}

/** Returns the name of a webhook status. */
export function statusLabel(t: Translate, status: WebhookStatus): string {
  switch (status) {
    case 'active':
      return t('webhookPage.status.active')
    case 'failing':
      return t('webhookPage.status.failing')
    case 'paused':
      return t('webhookPage.status.paused')
    default:
      return t('webhookPage.status.disabled')
  }
}

/** Returns the name of how a delivery was sent. */
export function triggerLabel(t: Translate, trigger: WebhookDelivery['trigger']): string {
  switch (trigger) {
    case 'manual':
      return t('webhookPage.deliveries.manual')
    case 'test':
      return t('webhookPage.deliveries.test')
    default:
      return t('webhookPage.deliveries.auto')
  }
}

/** Returns the name of the result of a delivery. */
export function deliveryStatusLabel(t: Translate, status: WebhookDelivery['status']): string {
  switch (status) {
    case 'succeeded':
      return t('webhookPage.deliveries.succeeded')
    case 'skipped':
      return t('webhookPage.deliveries.skipped')
    default:
      return t('webhookPage.deliveries.failed')
  }
}
