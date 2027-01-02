import assert from 'node:assert/strict'
import test from 'node:test'

import type { SLField, SLRecord } from '../src/types/bitable.ts'
import { compareRecords, TableContext } from '../src/utils/engine.ts'
import { expFromDisplay, expToDisplay, linkedRefs } from '../src/utils/formula.ts'
import { textToValue, valueToText } from '../src/utils/format.ts'
import { linkedRecords, linkedTables, newLinkedTable } from '../src/utils/linkedTables.ts'
import { recordTitle } from '../src/utils/recordTitle.ts'
import { checkFilters, checkFormulas, toField } from './fixtures.ts'

test('relation filters match the backend', () => checkFilters('relation_filters.json'))

test('relation formulas match the backend', () => checkFormulas('relation_formulas.json'))

const people = toField({ uid: 'fldPeople01', type: 'relation', metadata: { tableUID: 'tblPeople', multiple: true } })
const owner = toField({ uid: 'fldOwner001', type: 'relation', metadata: { tableUID: 'tblPeople', multiple: false } })
const name = toField({ uid: 'fldName0001', type: 'text', metadata: { default: '' } })
const record = (uid: string, data: SLRecord['data'] = {}): SLRecord => ({ uid, tableUID: 'tbl', data, createdAt: '', updatedAt: '' })

function link(fields: SLField[], records: SLRecord[]) {
  const context = new TableContext(fields)
  linkedTables.value = new Map([['tblPeople', newLinkedTable('tblPeople', fields, records, (r) => recordTitle(context, r))]])
}

test('linked records are shown and pasted by their titles', (t) => {
  t.after(() => (linkedTables.value = new Map()))
  link([name], [record('recAnn', { [name.uid]: 'Ann' }), record('recBob', { [name.uid]: 'Bob' }), record('recBob2', { [name.uid]: 'Bob' }), record('recTeam', { [name.uid]: 'Ann, Bob' }), record('recBlank')])
  assert.equal(valueToText(people, ['recBob', 'recAnn', 'recGone']), 'Bob, Ann')
  assert.deepEqual(linkedRecords(people, ['recBlank', 'recGone']).map((r) => [r.uid, r.title, !!r.record]), [['recBlank', 'record.untitled', true], ['recGone', '', false]])

  assert.deepEqual(textToValue(people, 'Bob；nobody、recAnn, Bob').value, ['recBob', 'recAnn'], 'the first record of a title is taken')
  assert.deepEqual(textToValue(people, 'Ann, Bob').value, ['recTeam'], 'the whole text comes first')
  assert.deepEqual(textToValue(owner, 'nobody, Bob, recAnn').value, ['recBob'])
  assert.equal(textToValue(people, 'nobody').value, null)

  const ctx = new TableContext([name, people])
  const rows = [record('r1', { [people.uid]: ['recBob'] }), record('r2'), record('r3', { [people.uid]: ['recAnn', 'recBob'] })]
  const sorted = [...rows].sort((a, b) => compareRecords(ctx, a, b, [{ fieldUID: people.uid, order: 'asc' }]))
  assert.deepEqual(sorted.map((r) => r.uid), ['r3', 'r1', 'r2'], 'relations sort by the title of the first record')
})

test('links of a table which is not loaded have no text', () => {
  assert.equal(valueToText(people, ['recAnn']), '')
  assert.equal(textToValue(people, 'Ann').value, null)
  assert.deepEqual(linkedRecords(people, ['recAnn']), [{ uid: 'recAnn', record: undefined, title: '' }])
  const score = toField({ uid: 'fldScore001', type: 'formula', metadata: { exp: '{fldPeople01.count} & "/" & {fldPeople01.fldScore001}' } })
  assert.equal(new TableContext([people, score]).text(record('r1', { [people.uid]: ['recAnn'] }), score), '1/', 'only the number is known')
})

test('titles leading back to the same record end', (t) => {
  t.after(() => (linkedTables.value = new Map()))
  const title = toField({ uid: 'fldTitle001', type: 'formula', metadata: { exp: '"<" & {fldPeople01} & ">"' } })
  link([title, people], [record('recA', { [people.uid]: ['recB'] }), record('recB', { [people.uid]: ['recA'] })])
  assert.equal(valueToText(people, ['recA']), '<<record.untitled>>')
})

test('references to linked records are edited by their labels', () => {
  const status = { ...toField({ uid: 'fldStatus01', type: 'text', metadata: {} }), label: 'Status' }
  const formula = { ...toField({ uid: 'fldTotal001', type: 'formula', metadata: { exp: '' } }), label: 'Total' }
  const tasks = { ...people, label: 'Tasks' }
  const dotted = { ...name, label: 'Tasks.Status' }
  const linkedFieldsOf = (f: SLField) => (f.uid === tasks.uid ? [status, formula] : [])
  const refs = linkedRefs(tasks, [status, formula])
  assert.deepEqual(refs.map((r) => r.ref), ['fldPeople01.count', 'fldPeople01.fldStatus01'], 'the formulas of the linked table can not be referenced')
  const exp = '{fldPeople01.count} & {fldPeople01.fldStatus01} & {fldPeople01}'
  const display = expToDisplay(exp, [tasks], linkedFieldsOf)
  assert.equal(display, `[${refs[0]!.label}] & [Tasks.Status] & [Tasks]`)
  assert.deepEqual(expFromDisplay(display, [tasks], linkedFieldsOf), { exp, unknown: [] })
  assert.equal(expFromDisplay('[Tasks.Status]', [tasks, dotted], linkedFieldsOf).exp, `{${name.uid}}`, 'a field of the table is preferred')
  assert.deepEqual(expFromDisplay('[Tasks.Total]', [tasks], linkedFieldsOf).unknown, ['Tasks.Total'])
})
