import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import test from 'node:test'
import { createPinia } from 'pinia'
import ts from 'typescript'
import { ref, shallowRef } from 'vue'

import type { useBaseStore } from '../src/stores/base.ts'
import type { SLField, SLRecord } from '../src/types/bitable.ts'
import * as directory from '../src/utils/directory.ts'
import * as engine from '../src/utils/engine.ts'
import * as format from '../src/utils/format.ts'
import * as linked from '../src/utils/linkedTables.ts'
import * as titles from '../src/utils/recordTitle.ts'
import { toField } from './fixtures.ts'

const source = readFileSync(new URL('../src/stores/base.ts', import.meta.url), 'utf8')
const compiled = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText
const require = createRequire(import.meta.url)
const settle = () => new Promise((resolve) => setTimeout(resolve))

const text = (uid: string) => toField({ uid, type: 'text', metadata: { default: '' } })
const relation = (uid: string, tableUID: string) => toField({ uid, type: 'relation', metadata: { tableUID, multiple: true } })
const record = (uid: string, data: SLRecord['data'] = {}): SLRecord => ({ uid, tableUID: '', data, createdAt: '', updatedAt: '' })

test('the tables linked by the current one are kept in sync and released', async (t) => {
  const data: Record<string, { fields: SLField[]; records: SLRecord[] }> = {
    tasks: { fields: [text('fldTask0001'), relation('fldPeople01', 'people'), relation('fldHidden01', 'hidden')], records: [record('recTask', { fldPeople01: ['recAnn'] })] },
    people: { fields: [text('fldName0001'), relation('fldTeam0001', 'teams')], records: [record('recAnn', { fldName0001: 'Ann' })] },
    teams: { fields: [text('fldTeamName')], records: [] },
  }
  const syncs: Sync[] = []
  const loads = new Map<string, Promise<void>>()
  class Sync {
    loading = ref(true)
    pendingCount = ref(0)
    idle = true
    disposed = false
    views = ref([{ uid: 'view' }])
    fields
    records
    constructor(_socket: unknown, _projectUID: string, readonly tableUID: string) {
      this.fields = shallowRef(data[tableUID]!.fields)
      this.records = shallowRef(data[tableUID]!.records)
      syncs.push(this)
    }
    async start() {
      await loads.get(this.tableUID)
      this.loading.value = false
    }
    dispose() { this.disposed = true }
  }
  const live = () => syncs.filter((s) => !s.disposed).map((s) => s.tableUID).sort()
  const syncOf = (uid: string) => syncs.findLast((s) => s.tableUID === uid && !s.disposed)!

  const dependencies: Record<string, unknown> = {
    '@arco-design/web-vue': { Message: { error: assert.fail } },
    '@/api/bitable': {
      projectsApi: { get: async (uid: string) => ({ uid, role: 'editor' }) },
      tablesApi: { list: async () => ({ tables: ['tasks', 'people', 'teams'].map((uid) => ({ uid, name: uid })) }) },
      membersApi: { list: async () => [] },
      syncApi: { resolveMembers: async () => ({ users: [], workflows: [] }) },
    },
    '@/api/shortcut': { shortcutsApi: { list: async () => [], jobs: async () => [] } },
    '@/collab/socket': { ProjectSocket: class { on() { return () => {} } connect() {} close() {} send() {} } },
    '@/collab/tableSync': { TableSync: Sync },
    '@/stores/auth': { useAuthStore: () => ({}) },
    '@/stores/projectWorkflows': { useProjectWorkflowsStore: () => ({ load: async () => {} }) },
    '@/i18n': { i18n: { global: { locale: ref('en') } }, t: (key: string) => key },
    '@/utils/role': { roleAtLeast: () => true },
    '@/utils/directory': directory,
    '@/utils/engine': engine,
    '@/utils/format': format,
    '@/utils/linkedTables': linked,
    '@/utils/recordTitle': titles,
  }
  const module = { exports: {} as { useBaseStore: typeof useBaseStore } }
  new Function('require', 'module', 'exports', compiled)((id: string) => dependencies[id] ?? (id.startsWith('@/') ? {} : require(id)), module, module.exports)
  const store = module.exports.useBaseStore(createPinia())
  t.after(() => { store.closeProject(); store.$dispose() })
  const people = data.tasks!.fields[1]!
  const shown = () => store.ctx.text(store.records[0]!, people)

  await store.openProject('project')
  let finish!: () => void
  loads.set('people', new Promise((resolve) => { finish = resolve }))
  await store.openTable('tasks')
  await settle()
  assert.deepEqual(live(), ['people', 'tasks'], 'the hidden table is not in the list, and the links of the linked table are not followed')
  assert.equal(shown(), '', 'the table is shown before the linked one is loaded')
  finish()
  await settle()
  assert.equal(shown(), 'Ann')

  syncOf('people').records.value = [record('recAnn', { fldName0001: 'Anna' })]
  assert.equal(shown(), 'Anna', 'the new title is shown at once')
  const before = linked.linkedTables.value.get('people')
  syncOf('tasks').records.value = [...syncOf('tasks').records.value]
  assert.equal(linked.linkedTables.value.get('people'), before, 'the titles are not computed again for other changes')

  await store.openTable('people')
  await settle()
  assert.deepEqual(live(), ['people', 'teams'], 'the current table was already loaded, the previous one is released')
  await store.openTable('tasks')
  await settle()
  assert.deepEqual(live(), ['people', 'tasks'])

  // The field is deleted while another linked table is loading.
  loads.set('teams', new Promise((resolve) => { finish = resolve }))
  syncOf('tasks').fields.value = [text('fldTask0001'), relation('fldTeams001', 'teams')]
  await settle()
  assert.deepEqual(live(), ['tasks', 'teams'])
  syncOf('tasks').fields.value = [text('fldTask0001')]
  await settle()
  finish()
  await settle()
  assert.deepEqual(live(), ['tasks'])
  assert.deepEqual([...linked.linkedTables.value.keys()], [])

  // A table linking to itself is not released as a linked one.
  syncOf('tasks').fields.value = [text('fldTask0001'), relation('fldParent01', 'tasks')]
  await settle()
  assert.deepEqual([...linked.linkedTables.value.keys()], ['tasks'])
  syncOf('tasks').fields.value = [text('fldTask0001')]
  await settle()
  assert.deepEqual(live(), ['tasks'])
  store.closeProject()
  assert.deepEqual(live(), [])
})
