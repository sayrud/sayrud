import type { CommentAttention } from '@/api/api'
import type { RecordComment } from '@/api/comments'
import { t } from '../i18n/translate.ts'
import { directory, userName, workflowName } from './directory.ts'

type AttentionStatus = CommentAttention['status']

const STATUS_NAMES: Record<AttentionStatus, () => string> = {
  pending: () => t('attention.pending'),
  answered: () => t('attention.answered'),
  withdrawn: () => t('attention.withdrawn'),
  replaced: () => t('attention.replaced'),
}

/** Colors of the status tags. */
export const ATTENTION_COLORS: Record<AttentionStatus, string> = { pending: 'orange', answered: 'green', withdrawn: 'gray', replaced: 'gray' }

/** How the question ended: the options chosen and who answered it, or only its status. */
export function attentionLabel(attention: CommentAttention): string {
  const chosen = attention.options.filter((o) => attention.answerOptionIds?.includes(o.id)).map((o) => o.title)
  const by = attention.status === 'answered' ? authorOf(attention.resolvedBy) : ''
  return [STATUS_NAMES[attention.status](), chosen.join(t('writers.separator')), by].filter(Boolean).join(' · ')
}

function authorOf(writer: CommentAttention['resolvedBy']): string {
  return writer?.workflowId ? (workflowName(writer.workflowId) ?? '') : userName(writer?.userId ?? 0)
}

/** Names of the members asked, empty if anyone can answer. */
export const askedNames = (ids: number[] | undefined) => (ids ?? []).map(userName).filter(Boolean).join(t('writers.separator'))

/** Whether the signed-in user can answer the question. */
export function canAnswer(comment: RecordComment): boolean {
  const { currentUserId } = directory.value
  const asked = comment.attention?.askedUserIds ?? []
  return !!currentUserId && currentUserId !== comment.author.userId && (!asked.length || asked.includes(currentUserId))
}
