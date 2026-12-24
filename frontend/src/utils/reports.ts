import type { CommentReport } from '@/api/api'
import type { RecordComment } from '@/api/comments'
import { t } from '../i18n/translate.ts'
import { taskOutcomeName } from './tableTemplates.ts'

type ReportStatus = CommentReport['status']

const STATUS_NAMES: Record<ReportStatus, () => string> = {
  progress: () => t('report.progress'),
  waiting: () => t('report.waiting'),
  ready: () => t('report.ready'),
  blocked: () => t('report.blocked'),
  failed: () => t('report.failed'),
  ended: () => t('report.ended'),
}

/** Colors of the status tags. */
export const REPORT_COLORS: Record<ReportStatus, string> = {
  progress: 'arcoblue',
  waiting: 'cyan',
  ready: 'purple',
  blocked: 'orange',
  failed: 'red',
  ended: 'green',
}

/** The status of the report, followed by the outcome if the task has ended. */
export function reportLabel(report: CommentReport): string {
  const status = STATUS_NAMES[report.status]()
  return report.outcome ? `${status} · ${taskOutcomeName(report.outcome)}` : status
}

/** A root comment, or the button showing the count reports before the next one. */
export type CommentEntry = { comment: RecordComment } | { run: number; count: number; open: boolean }

/** The reports of work going on or waiting for something else are read once and rarely again, unless someone replied. */
const isFoldable = (c: RecordComment) => (c.report?.status === 'progress' || c.report?.status === 'waiting') && !c.replies?.length

/** Folds each run of such reports of an agent into its last one, except the runs opened, which are identified by the ID of the first report. */
export function foldProgress(roots: RecordComment[], opened: ReadonlySet<number>): CommentEntry[] {
  const entries: CommentEntry[] = []
  for (let i = 0; i < roots.length; ) {
    const first = roots[i]!
    let end = i + 1
    if (isFoldable(first)) while (end < roots.length && isFoldable(roots[end]!) && roots[end]!.author.userId === first.author.userId) end++
    const run = roots.slice(i, end)
    const open = opened.has(first.id)
    if (run.length > 1) entries.push({ run: first.id, count: run.length - 1, open })
    entries.push(...(open ? run : run.slice(-1)).map((comment) => ({ comment })))
    i = end
  }
  return entries
}
