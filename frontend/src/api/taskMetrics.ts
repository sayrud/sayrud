import type { CostlyTask, ProjectTaskMetrics, TaskMetrics, TaskMetricsSummary } from './api'
import { client } from './client'

export type { CostlyTask, ProjectTaskMetrics, TaskMetrics, TaskMetricsSummary }

/** How much attention the agent tasks have taken from the people. */
export const taskMetricsApi = {
  /** The tasks which have ended in the last weeks, of a table or of the whole project. */
  project: async (projectUID: string, weeks: number, tableUID?: string) =>
    (await client.projects.getTaskMetrics(projectUID, { weeks, table: tableUID, timezone: Intl.DateTimeFormat().resolvedOptions().timeZone })).data,
  record: async (projectUID: string, tableUID: string, recordUID: string) => (await client.projects.getRecordTaskMetrics(projectUID, tableUID, recordUID)).data,
}
