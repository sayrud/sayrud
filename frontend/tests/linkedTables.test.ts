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
