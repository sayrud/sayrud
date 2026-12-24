import type { NotificationType } from '@/api/inbox'
import { t } from '../i18n/translate.ts'

const REASONS: Record<NotificationType, (name: string) => string> = {
  asked: (name) => t('inbox.asked', { name }),
  waiting: () => t('inbox.waiting'),
  mentioned: (name) => t('inbox.mentioned', { name }),
  assigned: (name) => t('inbox.assigned', { name }),
  ended: () => t('inbox.ended'),
}

/** Tells the user why, name is who caused it. */
export const reasonText = (type: NotificationType, name: string) => REASONS[type](name || t('inbox.someone'))

const TYPE_LABELS: Record<NotificationType, () => string> = {
  asked: () => t('inbox.typeAsked'),
  waiting: () => t('inbox.typeWaiting'),
  mentioned: () => t('inbox.typeMentioned'),
  assigned: () => t('inbox.typeAssigned'),
  ended: () => t('inbox.typeEnded'),
}

/** Every type with its label in the preferences, the ones needing an action first. */
export const notificationTypes = () => (Object.keys(TYPE_LABELS) as NotificationType[]).map((type) => ({ type, label: TYPE_LABELS[type]() }))
