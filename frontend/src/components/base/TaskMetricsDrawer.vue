<script setup lang="ts">
import { Message } from '@arco-design/web-vue'
import dayjs from 'dayjs'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { taskMetricsApi, type ProjectTaskMetrics, type TaskMetricsSummary } from '@/api/taskMetrics'
import MemberTag from '@/components/cell/MemberTag.vue'
import { useBaseStore } from '@/stores/base'
import { durationText } from '@/utils/duration'

/** How much attention the agent tasks which have ended took from the people, by week and by agent. */
const visible = defineModel<boolean>('visible', { required: true })
const { t, locale } = useI18n()
const store = useBaseStore()

const WEEKS = [4, 8, 12]
const weeks = ref(8)
/** The table of the tasks, empty for all of them. */
const tableUID = ref('')
const metrics = ref<ProjectTaskMetrics | null>(null)
const loading = ref(false)
let request = 0

watch(visible, (open) => {
  if (open) tableUID.value = store.activeTableUID
}, { immediate: true })
watch([visible, weeks, tableUID], async ([open]) => {
  if (!open || !store.project) return
  const current = ++request
  loading.value = true
  try {
    const data = await taskMetricsApi.project(store.project.uid, weeks.value, tableUID.value || undefined)
    if (current !== request) return
    metrics.value = data
    // The bots who have left are not among the members.
    void store.resolveWriters(data.agents.map((a) => a.userId), [])
  } catch (e) {
    if (current === request) Message.error(e instanceof Error ? e.message : String(e))
  } finally {
    if (current === request) loading.value = false
  }
}, { immediate: true })

const share = (s: TaskMetricsSummary) => (s.ended ? `${Math.round((s.withPeople / s.ended) * 100)}%` : '—')
const average = (s: TaskMetricsSummary, seconds: number) => (s.ended ? durationText(seconds, locale.value) : '—')
const tiles = computed(() => {
  const { total, previous } = metrics.value!
  return [
    { label: t('taskMetrics.completed'), of: (s: TaskMetricsSummary) => String(s.completed) },
    { label: t('taskMetrics.withPeople'), of: share },
    { label: t('taskMetrics.waiting'), of: (s: TaskMetricsSummary) => average(s, s.waitingSeconds) },
  ].map(({ label, of }) => ({ label, value: of(total), before: previous.ended ? of(previous) : '' }))
})
const mostCompleted = computed(() => Math.max(1, ...(metrics.value?.weeks ?? []).map((w) => w.completed)))
/** The rows of the two tables with the same columns. */
const groups = computed(() => {
  const data = metrics.value!
  const byWeek = data.weeks.map((w, i) => {
    const start = dayjs(w.start)
    return { key: w.start, label: i ? `${start.format('MM/DD')} – ${start.add(6, 'day').format('MM/DD')}` : t('taskMetrics.thisWeek'), userId: 0, bar: w.completed / mostCompleted.value, summary: w as TaskMetricsSummary }
  })
  const byAgent = data.agents.map((a) => ({ key: String(a.userId), label: t('taskMetrics.noAgent'), userId: a.userId, bar: 0, summary: a as TaskMetricsSummary }))
  return [{ title: t('taskMetrics.week'), rows: byWeek }, ...(byAgent.length > 1 ? [{ title: t('agentTask.agent'), rows: byAgent }] : [])]
})
const nothing = computed(() => !!metrics.value && !metrics.value.total.ended && !metrics.value.previous.ended)
</script>

<template>
  <a-drawer v-model:visible="visible" width="min(760px, 100vw)" :title="t('taskMetrics.title')" :footer="false" unmount-on-close>
    <div class="filters">
      <a-radio-group v-model="weeks" type="button">
        <a-radio v-for="n in WEEKS" :key="n" :value="n">{{ t('taskMetrics.lastWeeks', { n }) }}</a-radio>
      </a-radio-group>
      <a-select v-if="metrics && metrics.tables.length > 1" v-model="tableUID" class="table-filter" :aria-label="t('taskMetrics.table')">
        <a-option value="">{{ t('taskMetrics.allTables') }}</a-option>
        <a-option v-for="table in metrics.tables" :key="table.uid" :value="table.uid">{{ table.name }}</a-option>
      </a-select>
    </div>
    <a-spin :loading="loading" class="content">
      <a-empty v-if="nothing" :description="t('taskMetrics.empty')" />
      <template v-else-if="metrics">
        <dl class="tiles">
          <div v-for="tile in tiles" :key="tile.label" class="tile">
            <dt>{{ tile.label }}</dt>
            <dd>{{ tile.value }}</dd>
            <span class="text-desc">{{ tile.before ? t('taskMetrics.before', { n: weeks, value: tile.before }) : '&nbsp;' }}</span>
          </div>
        </dl>
        <p class="text-desc note">{{ t('taskMetrics.note') }}</p>

        <div v-for="group in groups" :key="group.title" class="table-scroll">
          <table>
            <thead>
              <tr>
                <th>{{ group.title }}</th>
                <th>{{ t('taskMetrics.completedOf') }}</th>
                <th class="number">{{ t('taskMetrics.withPeople') }}</th>
                <th class="number">{{ t('taskMetrics.waiting') }}</th>
                <th class="number">{{ t('taskMetrics.duration') }}</th>
                <th class="number">{{ t('taskMetrics.sentBack') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="row in group.rows" :key="row.key">
                <th scope="row"><MemberTag v-if="row.userId" :user-id="row.userId" small /><template v-else>{{ row.label }}</template></th>
                <td>
                  <div class="completed">
                    <span v-if="row.bar" class="bar" :style="{ width: `${row.bar * 96}px` }" />
                    <span>{{ row.summary.ended ? `${row.summary.completed} / ${row.summary.ended}` : '—' }}</span>
                  </div>
                </td>
                <td class="number">{{ share(row.summary) }}</td>
                <td class="number">{{ average(row.summary, row.summary.waitingSeconds) }}</td>
                <td class="number">{{ average(row.summary, row.summary.durationSeconds) }}</td>
                <td class="number">{{ row.summary.ended ? row.summary.sentBack : '—' }}</td>
              </tr>
            </tbody>
          </table>
        </div>

        <template v-if="metrics.tasks.length">
          <h3>{{ t('taskMetrics.costly') }}</h3>
          <div v-for="task in metrics.tasks" :key="`${task.tableUID}/${task.recordUID}`" class="task">
            <router-link class="ellipsis" :to="{ path: `/base/${store.project!.uid}/${task.tableUID}`, query: { record: task.recordUID } }" @click="visible = false">{{ task.title }}</router-link>
            <span class="text-desc">{{ t('taskMetrics.taskLine', { waiting: durationText(task.waitingSeconds, locale), interventions: task.interventions, sentBack: task.sentBack }) }}</span>
          </div>
        </template>
      </template>
    </a-spin>
  </a-drawer>
</template>

<style scoped>
.filters {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
  margin-bottom: 20px;
}
.filters :deep(.table-filter) {
  width: 200px;
}
.content {
  display: block;
  min-height: 200px;
}
.tiles {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(160px, 1fr));
  gap: 12px;
  margin: 0;
}
.tile {
  padding: 14px 16px;
  border: 1px solid var(--line-divider);
  border-radius: 8px;
}
.tile dt {
  color: var(--text-caption);
  font-size: 13px;
}
.tile dd {
  margin: 4px 0;
  color: var(--text-title);
  font-size: 26px;
  font-weight: 600;
  line-height: 34px;
}
.note {
  margin: 10px 0 20px;
}
.table-scroll {
  margin-bottom: 24px;
  overflow-x: auto;
}
table {
  width: 100%;
  border-collapse: collapse;
  font-size: 13px;
}
th,
td {
  padding: 8px 10px;
  border-bottom: 1px solid var(--line-divider);
  text-align: left;
  white-space: nowrap;
}
thead th {
  color: var(--text-caption);
  font-weight: 400;
}
tbody th {
  font-weight: 400;
}
.number {
  text-align: right;
  font-variant-numeric: tabular-nums;
}
.completed {
  display: flex;
  align-items: center;
  gap: 8px;
  font-variant-numeric: tabular-nums;
}
.bar {
  height: 8px;
  border-radius: 0 4px 4px 0;
  background: var(--color-primary);
}
h3 {
  margin: 0 0 4px;
  color: var(--text-title);
  font-size: 14px;
}
.task {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 16px;
  padding: 8px 0;
  border-bottom: 1px solid var(--line-divider);
}
.task a {
  min-width: 0;
  color: var(--color-primary);
  text-decoration: none;
}
.task a:hover {
  text-decoration: underline;
}
.task .text-desc {
  flex: none;
}
</style>
