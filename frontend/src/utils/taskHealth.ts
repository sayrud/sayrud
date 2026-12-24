import type { FieldRole, FieldType, QueryFilter, SLField } from '@/types/bitable'
import { TASK_STAGES } from './tableTemplates.ts'

export type TaskProblemKey = 'stalled' | 'failed' | 'waiting'

export interface TaskProblem {
  key: TaskProblemKey
  /** The conditions which all of the tasks with the problem meet. */
  filter: QueryFilter[]
}

/** What can be wrong with the agent tasks of a table, nothing for a table without them. */
export function taskProblems(fields: SLField[]): TaskProblem[] {
  const byRole = (role: FieldRole, type: FieldType) => fields.find((f) => f.role === role && f.type === type)
  const stage = byRole('stage', 'single_select')
  if (!stage) return []
  const inStages = (...stages: string[]): QueryFilter => ({ fieldUID: stage.uid, operation: 'in', value: JSON.stringify(stages) })
  const filled = (field: SLField): QueryFilter => ({ fieldUID: field.uid, operation: 'not_empty', value: '' })
  const problems: TaskProblem[] = [
    { key: 'failed', filter: [inStages(TASK_STAGES.failed)] },
    { key: 'waiting', filter: [inStages(TASK_STAGES.answer, TASK_STAGES.review, TASK_STAGES.blocked)] },
  ]
  // The formula tells which tasks have had no progress for too long, they only count if an agent should be working on them.
  const stalled = byRole('stalled', 'formula')
  const agent = byRole('agent', 'member')
  if (stalled) problems.unshift({ key: 'stalled', filter: [inStages(TASK_STAGES.queued, TASK_STAGES.working), ...(agent ? [filled(agent)] : []), filled(stalled)] })
  return problems
}
