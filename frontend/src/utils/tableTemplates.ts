import type { FieldAction, FieldMetadata, FieldRole, FieldType, MemberMetadata, QueryFilter, SelectOption, ViewConfig, ViewType, WriterKind } from '@/types/bitable'
import { t } from '../i18n/translate.ts'
import { ME_FILTER_VALUE } from './directory.ts'
import { defaultMetadata } from './fieldTypes.ts'
import { newFieldUID, newOptionUID } from './id.ts'
import { defaultViewConfig, viewTypeInfo } from './view.ts'

interface TemplateField {
  uid: string
  label: string
  type: FieldType
  metadata: FieldMetadata
  writers?: WriterKind[]
  role?: FieldRole
}

/** The fields, the empty records and the views of a new table. */
export interface TableContent {
  fields: TemplateField[]
  records?: number
  views: { name: string; type: ViewType; config: ViewConfig }[]
}

const newField = (label: string, type: FieldType, metadata: object = {}, extra: Pick<TemplateField, 'writers' | 'role'> = {}): TemplateField => ({
  uid: newFieldUID(),
  label,
  type,
  metadata: { ...defaultMetadata(type), ...metadata } as FieldMetadata,
  ...extra,
})

/** The table created without a template. */
export function blankTable(): TableContent {
  const options = [1, 2].map((n, color): SelectOption => ({ uid: newOptionUID(), name: t('base.defaultOption', { n }), color }))
  return {
    fields: [newField(t('base.defaultTextField'), 'text'), newField(t('base.defaultSelectField'), 'single_select', { options }), newField(t('base.defaultDateField'), 'datetime')],
    records: 5,
    views: [{ name: viewTypeInfo('grid').defaultName, type: 'grid', config: defaultViewConfig() }],
  }
}

// ---- Agent tasks ----

/** The options of the stage field with their UIDs, the same as db.TaskStage of the backend, by which the reports of the agents choose the stage. */
export const TASK_STAGES = {
  queued: 'optQueued',
  working: 'optWorking',
  answer: 'optAnswer',
  review: 'optReview',
  blocked: 'optBlocked',
  failed: 'optFailed',
  waiting: 'optWaiting',
  ended: 'optEnded',
} as const

/** The stages waiting for a person. */
export const PERSON_STAGES: string[] = [TASK_STAGES.answer, TASK_STAGES.review, TASK_STAGES.blocked, TASK_STAGES.failed]

/** The options of the outcome field with their UIDs, the same as db.TaskOutcome of the backend. */
export const TASK_OUTCOMES = {
  completed: 'optCompleted',
  merged: 'optMerged',
  closed: 'optClosed',
  stopped: 'optStopped',
  dropped: 'optDropped',
} as const

// Indexes in TAG_COLORS.
const STAGE_COLORS: Record<keyof typeof TASK_STAGES, number> = { queued: 9, working: 8, answer: 2, review: 4, blocked: 7, failed: 3, waiting: 5, ended: 1 }
const OUTCOME_COLORS: Record<keyof typeof TASK_OUTCOMES, number> = { completed: 1, merged: 4, closed: 0, stopped: 2, dropped: 9 }

const stageNames: Record<keyof typeof TASK_STAGES, () => string> = {
  queued: () => t('agentTask.queued'),
  working: () => t('agentTask.working'),
  answer: () => t('agentTask.answer'),
  review: () => t('agentTask.review'),
  blocked: () => t('agentTask.blocked'),
  failed: () => t('agentTask.failed'),
  waiting: () => t('agentTask.waiting'),
  ended: () => t('agentTask.ended'),
}
const outcomeNames: Record<keyof typeof TASK_OUTCOMES, () => string> = {
  completed: () => t('agentTask.completed'),
  merged: () => t('agentTask.merged'),
  closed: () => t('agentTask.closed'),
  stopped: () => t('agentTask.stopped'),
  dropped: () => t('agentTask.dropped'),
}
export const taskOutcomeName = (outcome: keyof typeof TASK_OUTCOMES) => outcomeNames[outcome]()

/** What the people ask the agent for, the UIDs are in the events. */
function taskActions(): FieldAction[] {
  const { queued, review, blocked, failed, ended, ...active } = TASK_STAGES
  return [
    { uid: 'actStop', name: t('agentTask.stop'), icon: 'stop', confirm: t('agentTask.stopConfirm'), options: [queued, ...Object.values(active), review, blocked, failed] },
    { uid: 'actRetry', name: t('agentTask.retry'), icon: 'retry', options: [blocked, failed] },
    { uid: 'actReevaluate', name: t('agentTask.reevaluate'), icon: 'evaluate', options: [queued, review, ended] },
  ]
}

function optionsOf<K extends string>(uids: Record<K, string>, names: Record<K, () => string>, colors: Record<K, number>): SelectOption[] {
  return (Object.keys(uids) as K[]).map((key) => ({ uid: uids[key], name: names[key](), color: colors[key] }))
}

/** After how many hours without progress a task counts as stalled, the same as the first reminders. */
const STALLED_HOURS = 2

/** The board of the tasks done by the agents, a new task is given to the bot if there is one. */
export function agentTaskTable(botId?: number): TableContent {
  /** The agents and the workflows write what the agents are responsible for, the people only read it. */
  const writers: WriterKind[] = ['bot', 'workflow']
  const member = (metadata: Partial<MemberMetadata>): Partial<MemberMetadata> => metadata
  const dateTime = { format: 'YYYY/MM/DD', with_time: true }

  const title = newField(t('agentTask.title'), 'text')
  const request = newField(t('agentTask.request'), 'long_text')
  const stage = newField(t('agentTask.stage'), 'single_select', { options: optionsOf(TASK_STAGES, stageNames, STAGE_COLORS), default: TASK_STAGES.queued, actions: taskActions() }, { writers, role: 'stage' })
  const report = newField(t('agentTask.report'), 'long_text', {}, { writers, role: 'report' })
  const agent = newField(t('agentTask.agent'), 'member', member({ botsOnly: true, ...(botId && { default: [botId] }) }), { role: 'agent' })
  const requester = newField(t('agentTask.requester'), 'member', member({ default: [ME_FILTER_VALUE] }), { role: 'requester' })
  const watchers = newField(t('agentTask.watchers'), 'member', member({ multiple: true }), { role: 'watchers' })
  const link = newField(t('agentTask.link'), 'url')
  const outcome = newField(t('agentTask.outcome'), 'single_select', { options: optionsOf(TASK_OUTCOMES, outcomeNames, OUTCOME_COLORS) }, { writers, role: 'outcome' })
  const progressAt = newField(t('agentTask.progressAt'), 'datetime', { ...dateTime, default: 'now' }, { writers, role: 'progress_at' })
  const endedAt = newField(t('agentTask.endedAt'), 'datetime', dateTime, { writers, role: 'ended_at' })
  const mandate = newField(t('agentTask.mandate'), 'long_text', {}, { writers, role: 'mandate' })
  const hours = `DATEDIF({${progressAt.uid}}, NOW(), "H")`
  const stalled = newField(t('agentTask.stalled'), 'formula', { exp: `IF(AND(ISBLANK({${endedAt.uid}}), ${hours} >= ${STALLED_HOURS}), ${hours}, "")` }, { role: 'stalled' })

  const hide = (...fields: TemplateField[]) => fields.map((f) => f.uid)
  const isMe = (field: TemplateField): QueryFilter => ({ fieldUID: field.uid, operation: 'in', value: JSON.stringify([ME_FILTER_VALUE]) })
  return {
    fields: [title, request, stage, report, stalled, agent, requester, watchers, link, outcome, progressAt, endedAt, mandate],
    views: [
      {
        name: t('agentTask.needsMe'),
        type: 'grid',
        config: defaultViewConfig({
          filter: [
            { fieldUID: stage.uid, operation: 'in', value: JSON.stringify(PERSON_STAGES) },
            { ...isMe(requester), or: [isMe(watchers)] },
          ],
          hiddenFields: hide(request, watchers, outcome, progressAt, endedAt, mandate),
          fieldWidths: { [report.uid]: 360 },
          rowHeight: 'medium',
        }),
      },
      {
        name: t('agentTask.active'),
        type: 'kanban',
        config: defaultViewConfig({
          filter: [{ fieldUID: stage.uid, operation: 'neq', value: TASK_STAGES.ended }],
          hiddenFields: hide(request, watchers, outcome, progressAt, endedAt, mandate),
          kanbanFieldUID: stage.uid,
        }),
      },
      {
        name: t('agentTask.ended'),
        type: 'grid',
        config: defaultViewConfig({
          filter: [{ fieldUID: stage.uid, operation: 'eq', value: TASK_STAGES.ended }],
          sort: [{ fieldUID: endedAt.uid, order: 'desc' }],
          group: [{ fieldUID: outcome.uid }],
          hiddenFields: hide(request, stage, stalled, watchers, progressAt, mandate),
        }),
      },
    ],
  }
}

/** A template to create a table from. */
export interface TableTemplate {
  id: string
  name: string
  description: string
  /** Asks for the bot doing the tasks. */
  withBot: boolean
  create: (botId?: number) => TableContent
  /** The workflows to create along with the table, by the names of the templates of the server. */
  reminders: { template: 'task_stalled' | 'task_waiting'; name: (table: string) => string }[]
}

export const TABLE_TEMPLATES: TableTemplate[] = [
  {
    id: 'agent_tasks',
    get name() {
      return t('tableTemplate.agentTasks')
    },
    get description() {
      return t('tableTemplate.agentTasksDescription')
    },
    withBot: true,
    create: agentTaskTable,
    reminders: [
      { template: 'task_stalled', name: (table) => t('tableTemplate.stalledReminder', { table }) },
      { template: 'task_waiting', name: (table) => t('tableTemplate.waitingReminder', { table }) },
    ],
  },
]
