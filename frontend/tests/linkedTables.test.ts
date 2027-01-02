import assert from 'node:assert/strict'
import test from 'node:test'

import type { SLField, SLRecord } from '../src/types/bitable.ts'
import * as linked from '../src/utils/linkedTables.ts'
import { newBaseStore, record, settle } from './baseStore.ts'
import { toField } from './fixtures.ts'

const text = (uid: string) => toField({ uid, type: 'text', metadata: { default: '' } })
const relation = (uid: string, tableUID: string) => toField({ uid, type: 'relation', metadata: { tableUID, multiple: true } })

test('the tables linked by the current one are kept in sync and released', async (t) => {
  const data: Record<string, { fields: SLField[]; records: SLRecord[] }> = {
    tasks: { fields: [text('fldTask0001'), relation('fldPeople01', 'people'), relation('fldHidden01', 'hidden')], records: [record('recTask', { fldPeople01: ['recAnn'] })] },
    people: { fields: [text('fldName0001'), relation('fldTeam0001', 'teams')], records: [record('recAnn', { fldName0001: 'Ann' })] },
    teams: { fields: [text('fldTeamName')], records: [] },
  }
  const { store, syncs, loads } = newBaseStore(t, data)
  const live = () => syncs.filter((s) => !s.disposed).map((s) => s.tableUID).sort()
  const syncOf = (uid: string) => syncs.findLast((s) => s.tableUID === uid && !s.disposed)!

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

test('a table which could not be loaded is loaded again when it is opened', async (t) => {
  const { store, syncs, loads } = newBaseStore(t, {
    tasks: { fields: [text('fldTask0001'), relation('fldPeople01', 'people')], records: [] },
    people: { fields: [text('fldName0001')], records: [record('recAnn', { fldName0001: 'Ann' })] },
  })
  await store.openProject('project')
  loads.set('people', Promise.reject(new Error('offline')))
  await store.openTable('tasks')
  await settle()
  assert.deepEqual(syncs.filter((s) => !s.disposed).map((s) => s.tableUID), ['tasks'])

  loads.delete('people')
  let opened = false
  void store.openTable('people').then(() => { opened = true })
  await settle()
  assert.equal(opened, true)
  assert.deepEqual(store.records.map((r) => r.uid), ['recAnn'])
})

test('a copy has all the records, and its views filter by the copied ones', async (t) => {
  const filter = (operation: string, value: string) => ({ fieldUID: 'fldParent01', operation, value })
  const config = {
    filter: [
      { ...filter('in', JSON.stringify(['recParent00001', 'recGone0000001'])), or: [filter('eq', 'recParent00001')] },
      { fieldUID: 'fldPeople01', operation: 'eq', value: 'recAnn00000001' },
    ],
    fieldWidths: {}, summary: {},
  }
  const { store, syncs, loads, submitted } = newBaseStore(t, {
    other: { fields: [text('fldOther001'), relation('fldTasks001', 'tasks')], records: [] },
    tasks: {
      fields: [text('fldTask0001'), relation('fldParent01', 'tasks'), relation('fldPeople01', 'people')],
      records: [record('recParent00001', { fldTask0001: 'Parent' }), record('recChild000001', { fldParent01: ['recParent00001'], fldPeople01: ['recAnn00000001'] })],
    },
  })
  await store.openProject('project')
  // The table is still being loaded as it is linked by the one opened.
  let finish!: () => void
  loads.set('tasks', new Promise((resolve) => { finish = resolve }))
  await store.openTable('other')
  await settle()
  const source = syncs.findLast((s) => s.tableUID === 'tasks')!
  source.views.value = [{ uid: 'view', name: 'Children', type: 'grid', config }] as unknown as typeof source.views.value
  const copying = store.duplicateTable('tasks')
  await settle()
  finish()
  await copying

  const actions = submitted.at(-1)!.actions
  const [parent, child] = actions.filter((a) => a.action === 'record.add')
  const field = (label: number) => actions.filter((a) => a.action === 'field.add')[label]!.fieldUID!
  assert.deepEqual(child!.values![field(1)], [parent!.recordUID])
  assert.notEqual(parent!.recordUID, 'recParent00001')
  const copied = (actions.find((a) => a.action === 'view.add')!.view!.config as unknown as { filter: { value: string; or?: { value: string }[] }[] }).filter
  assert.deepEqual(JSON.parse(copied[0]!.value), [parent!.recordUID, 'recGone0000001'])
  assert.equal(copied[0]!.or![0]!.value, parent!.recordUID)
  assert.equal(copied[1]!.value, 'recAnn00000001', 'the records of the other tables are not copied')
})
