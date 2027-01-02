import assert from 'node:assert/strict'
import test from 'node:test'

import type { TableData } from '../src/collab/model.ts'
import type { Action, Operation } from '../src/collab/types.ts'
import type { FieldShortcut, SLField, WriterKind } from '../src/types/bitable.ts'
import { isEditableField } from '../src/utils/fieldTypes.ts'
import { isEmptyValue } from '../src/utils/format.ts'
import { isLockedField, isRestricted, WRITER_KINDS } from '../src/utils/writers.ts'
import { loadModule, newBaseStore, record } from './baseStore.ts'
import { toField } from './fixtures.ts'

const field = (uid: string, type: SLField['type'], writers?: WriterKind[], metadata = {}): SLField => ({ ...toField({ uid, type, metadata }), writers })

test('only the fields without human writers are locked', () => {
  const locked = (writers?: WriterKind[]) => isLockedField(field('fldText0001', 'text', writers))
  assert.equal(locked(), false)
  assert.equal(locked(WRITER_KINDS), false)
  assert.equal(locked(['human', 'bot']), false)
  assert.equal(locked(['bot']), true)
  assert.equal(locked(['bot', 'workflow']), true)
  assert.equal(isEditableField(field('fldText0001', 'text', ['bot'])), false)
  assert.equal(isEditableField(field('fldText0001', 'text', ['human'])), true)
  assert.equal(isEditableField(field('fldFormula1', 'formula')), false)
})

test('the writers of the fields follow the operations', () => {
  const { applyOperations } = loadModule<{ applyOperations: (data: TableData, operations: Operation[], tableUID: string) => TableData }>('../src/collab/model.ts', {
    '@/utils/format': { isEmptyValue },
    '@/utils/writers': { isRestricted },
  })
  let data: TableData = { fields: [], views: [], records: [] }
  const apply = (...actions: Action[]) => {
    data = applyOperations(data, [{ command: '', actions }], 'tbl')
    return data.fields.map((f) => f.writers)
  }
  assert.deepEqual(
    apply(
      { action: 'field.add', fieldUID: 'fldStage001', field: { label: 'Stage', type: 'text', writers: ['bot'] } },
      { action: 'field.add', fieldUID: 'fldTitle001', field: { label: 'Title', type: 'text', writers: ['human', 'bot', 'workflow'] } },
    ),
    [['bot'], undefined],
    'all the kinds of writers are no restriction',
  )
  assert.deepEqual(apply({ action: 'field.set', fieldUID: 'fldStage001', field: { label: 'State' } }), [['bot'], undefined], 'the other changes keep the writers')
  assert.deepEqual(apply({ action: 'field.setType', fieldUID: 'fldStage001', field: { type: 'number' } }), [['bot'], undefined])
  assert.deepEqual(apply({ action: 'field.set', fieldUID: 'fldTitle001', field: { writers: ['human'] } }), [['bot'], ['human']])
  assert.deepEqual(apply({ action: 'field.set', fieldUID: 'fldStage001', field: { writers: ['human', 'bot', 'workflow'] } }), [undefined, ['human']])
  assert.equal('writers' in data.fields[0]!, false)
})

test('the locked fields only take their defaults and are left out of the edits', async (t) => {
  const { store, submitted, messages } = newBaseStore(t, {
    tasks: {
      fields: [
        field('fldTitle001', 'text', undefined, { default: 'Untitled' }),
        field('fldStage001', 'text', ['bot'], { default: 'Queued' }),
        field('fldResult01', 'text', ['bot', 'workflow'], { default: '' }),
        field('fldFormula1', 'formula', undefined, { exp: '1' }),
      ],
      records: [record('recOne', { fldTitle001: 'One', fldStage001: 'Running' }), record('recTwo', { fldTitle001: 'Two' })],
    },
  })
  await store.openProject('project')
  await store.openTable('tasks')
  const actions = () => submitted.splice(0).flatMap((o) => o.actions)
  const added = () => actions().map((a) => a.values)

  await store.createRecord()
  assert.deepEqual(added(), [{ fldTitle001: 'Untitled', fldStage001: 'Queued' }])
  await store.createRecord({ fldTitle001: 'Three', fldStage001: 'Done', fldResult01: 'x', fldFormula1: 1 })
  assert.deepEqual(added(), [{ fldTitle001: 'Three', fldStage001: 'Queued' }])
  await store.duplicateRecord('recOne')
  assert.deepEqual(added(), [{ fldTitle001: 'One', fldStage001: 'Queued' }], 'a copy starts from the default of the locked field')

  await store.updateRecords([
    { uid: 'recOne', data: { fldTitle001: '1', fldStage001: 'Done' } },
    { uid: 'recTwo', data: { fldResult01: 'x' } },
  ])
  assert.deepEqual(actions(), [{ action: 'record.set', recordUID: 'recOne', values: { fldTitle001: '1' } }])
  assert.equal(messages.length, 1, 'the user is told once')
  await store.updateCell('recTwo', 'fldResult01', 'x')
  assert.deepEqual(actions(), [])
  assert.equal(messages.length, 2)
  await store.updateRecords([{ uid: 'recOne', data: { fldStage001: 'Running' } }])
  assert.equal(messages.length, 2, 'an unchanged value is no edit')

  await store.createField({ label: 'Notes', type: 'text', metadata: { default: '' }, writers: ['bot'] })
  assert.deepEqual(actions()[0]!.field!.writers, ['bot'])
  await store.updateField('fldStage001', { writers: ['human', 'bot'] })
  assert.deepEqual(actions(), [{ action: 'field.set', fieldUID: 'fldStage001', field: { writers: ['human', 'bot'] } }])
  await store.updateField('fldStage001', { label: 'State' })
  assert.deepEqual(actions(), [{ action: 'field.set', fieldUID: 'fldStage001', field: { label: 'State', metadata: undefined } }])
})

test('the people are among the writers as long as a field has a shortcut', async (t) => {
  const shortcut = { id: 'summary', inputs: {} } as FieldShortcut
  const { store, syncs, submitted } = newBaseStore(t, {
    tasks: { fields: [field('fldTitle001', 'text'), { ...field('fldBrief001', 'text'), shortcut }, field('fldStage001', 'text', ['bot'])], records: [] },
  })
  await store.openProject('project')
  await store.openTable('tasks')
  syncs[0]!.views.value = []
  const actions = () => submitted.splice(0).flatMap((o) => o.actions.map((a) => a.action + (a.field?.writers ? `:${a.field.writers.join('+')}` : '')))

  await store.updateField('fldBrief001', { shortcut: null, writers: ['bot'] })
  assert.deepEqual(actions(), ['field.setShortcut', 'field.set:bot'])
  await store.updateField('fldBrief001', { type: 'number', shortcut: null, writers: ['bot'] })
  assert.deepEqual(actions(), ['field.setType', 'field.setShortcut', 'field.set:bot'])
  await store.updateField('fldStage001', { shortcut, writers: ['human', 'bot'] })
  assert.deepEqual(actions(), ['field.set:human+bot', 'field.setShortcut'])
  await store.updateField('fldBrief001', { shortcut, writers: ['human'] })
  assert.deepEqual(actions(), ['field.set:human'], 'the same shortcut is not set again')
})
