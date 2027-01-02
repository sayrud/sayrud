import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import test from 'node:test'
import dayjs from 'dayjs'
import ts from 'typescript'
import * as vue from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'

import type { ProjectTaskMetrics, TaskMetricsSummary } from '../src/api/api.ts'
import * as duration from '../src/utils/duration.ts'
import { settle } from './baseStore.ts'

const require = createRequire(import.meta.url)
const summary = (ended: number, more: Partial<TaskMetricsSummary> = {}): TaskMetricsSummary => ({ ended, completed: ended, withPeople: 0, waitingSeconds: 0, durationSeconds: 0, sentBack: 0, ...more })

test('the metrics start with the table shown and follow the filters', async (t) => {
  const file = readFileSync(new URL('../src/components/base/TaskMetricsDrawer.vue', import.meta.url), 'utf8')
  const compiled = ts.transpileModule(compileScript(parse(file).descriptor, { id: 'metrics-test' }).content, { compilerOptions: { module: ts.ModuleKind.CommonJS } }).outputText
  const module = { exports: {} as { default?: { setup: (props: object, context: object) => unknown } } }
  const requests: unknown[][] = []
  const answers: ((data: ProjectTaskMetrics) => void)[] = []
  const named: number[][] = []
  const visible = vue.ref(true)
  const dependencies: Record<string, unknown> = {
    vue: { ...vue, useModel: () => visible },
    dayjs: { default: dayjs },
    '@arco-design/web-vue': { Message: { error: assert.fail } },
    'vue-i18n': { useI18n: () => ({ t: (key: string, args?: object) => (args ? `${key} ${JSON.stringify(args)}` : key), locale: vue.ref('en') }) },
    '@/api/taskMetrics': { taskMetricsApi: { project: (...args: unknown[]) => (requests.push(args), new Promise((resolve) => answers.push(resolve))) } },
    '@/stores/base': { useBaseStore: () => ({ project: { uid: 'prj' }, activeTableUID: 'tblTasks', resolveWriters: async (users: number[]) => void named.push(users) }) },
    '@/utils/duration': duration,
  }
  new Function('require', 'module', 'exports', compiled)((id: string) => dependencies[id] ?? (id.endsWith('.vue') ? {} : require(id)), module, module.exports)
  const scope = vue.effectScope()
  t.after(() => scope.stop())
  const drawer = scope.run(() => module.exports.default!.setup({}, { expose: () => {}, emit: () => {} })) as {
    weeks: vue.Ref<number>; tableUID: vue.Ref<string>; metrics: vue.Ref<ProjectTaskMetrics | null>; nothing: vue.ComputedRef<boolean>
    tiles: vue.ComputedRef<{ value: string; before: string }[]>
    groups: vue.ComputedRef<{ title: string; rows: { label: string; userId: number; bar: number }[] }[]>
  }
  assert.deepEqual(requests, [['prj', 8, 'tblTasks']])
  const data: ProjectTaskMetrics = {
    tables: [], total: summary(3, { completed: 2, withPeople: 1, waitingSeconds: 5_400 }), previous: summary(0), tasks: [],
    weeks: [{ start: '2026-12-21', ...summary(0) }, { start: '2026-12-14', ...summary(3, { completed: 2 }) }, { start: '2026-12-07', ...summary(1) }], agents: [{ userId: 4, ...summary(3) }],
  }
  answers[0]!(data)
  await settle()
  assert.deepEqual(drawer.tiles.value.map((tile) => [tile.value, tile.before]), [['2', ''], ['33%', ''], ['1.5 hours', '']], 'nothing to compare with')
  assert.deepEqual(drawer.groups.value.map((g) => g.rows.map((r) => [r.label, r.bar])), [[['taskMetrics.thisWeek', 0], ['12/14 – 12/20', 1], ['12/07 – 12/13', 0.5]]], 'a single agent needs no table')

  drawer.weeks.value = 12
  await settle()
  drawer.tableUID.value = ''
  await settle()
  assert.deepEqual(requests.slice(1), [['prj', 12, 'tblTasks'], ['prj', 12, undefined]])
  answers[2]!({ ...data, previous: summary(4, { withPeople: 3 }), agents: [{ userId: 4, ...summary(2) }, { userId: 0, ...summary(1) }] })
  answers[1]!({ ...data, total: summary(0), previous: summary(0) })
  await settle()
  assert.equal(drawer.nothing.value, false, 'an earlier answer does not replace a later one')
  assert.match(drawer.tiles.value[1]!.before, /"n":12,"value":"75%"|^75%$/)
  assert.deepEqual(drawer.groups.value[1]!.rows.map((r) => r.userId), [4, 0])
  assert.deepEqual(named, [[4], [4, 0]], 'the agents may have left the project')
})
