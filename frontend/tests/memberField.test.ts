import assert from 'node:assert/strict'
import test from 'node:test'

import type { SLRecord } from '../src/types/bitable.ts'
import { addResolved, resetDirectory, setMembers, unresolvedIds, userOf } from '../src/utils/directory.ts'
import { cellValue, textToValue, valueToText } from '../src/utils/format.ts'
import { checkFilters, checkFormulas, toField, user } from './fixtures.ts'

test('member and writer filters and sorting match the backend', () => checkFilters('member_filters.json'))

test('member and system formulas match the backend', () => checkFormulas('member_formulas.json'))

test('members are shown, pasted and resolved by the directory', () => {
  resetDirectory(1)
  const ann = user(1, 'Ann', 'ann@example.com')
  const bob = user(2, 'Bob', 'bob@example.com')
  setMembers([ann, bob])
  addResolved([{ user: user(3, 'Left', 'left@example.com'), left: true }], [{ id: 7, name: 'Nightly sync' }], [3, 99], [7])

  const multiple = toField({ uid: 'fldTeam0001', type: 'member', metadata: { multiple: true } })
  const single = toField({ uid: 'fldOwner001', type: 'member', metadata: { multiple: false } })
  const editor = toField({ uid: 'fldEditor01', type: 'updated_by', metadata: {} })
  const created = toField({ uid: 'fldCreated1', type: 'created_at', metadata: { format: 'YYYY-MM-DD', with_time: false } })

  assert.equal(valueToText(multiple, [1, 3, 99]), 'Ann, Left', 'the members who left keep their names')
  assert.deepEqual(textToValue(multiple, 'BOB@example.com, Ann, Nobody').value, [2, 1])
  assert.deepEqual(textToValue(single, 'Ann, Bob').value, [1])
  assert.equal(textToValue(multiple, 'Left').value, null, 'the users who left are not matched')

  const record: SLRecord = { uid: 'rec1', tableUID: 'tbl', data: {}, createdAt: '2026-11-03T08:30:00Z', updatedAt: '2026-11-03T09:00:00Z', updatedBy: { workflowId: 7 } }
  assert.deepEqual(cellValue(record, editor), { workflowId: 7 })
  assert.equal(valueToText(editor, cellValue(record, editor)), 'Nightly sync')
  assert.equal(valueToText(created, cellValue(record, created)).length, 10)
  assert.equal(cellValue({ ...record, updatedBy: {} }, editor), null, 'unknown writers are empty')

  const pending = unresolvedIds([multiple, editor], [
    { ...record, data: { fldTeam0001: [1, 4, 99] }, createdBy: { userId: 5 }, updatedBy: { workflowId: 8 } },
  ])
  assert.deepEqual(pending, { userIds: [4, 5], workflowIds: [8] }, 'the known and missing IDs are not requested again')
})

test('only the removed collaborators are left, the other writers such as admins are not', () => {
  resetDirectory(1)
  const ann = user(1, 'Ann', 'ann@example.com')
  const bob = user(2, 'Bob', 'bob@example.com')
  setMembers([ann, bob])
  addResolved([{ user: user(5, 'Admin', 'admin@example.com'), left: false }], [], [5])
  setMembers([ann])
  assert.equal(userOf(2)?.left, true, 'a member missing from the refreshed list has left')
  assert.equal(userOf(5)?.left, false, 'a writer who never joined is not shown as left')
  addResolved([{ user: bob, left: true }], [], [2])
  setMembers([ann, bob])
  assert.equal(userOf(2)?.left, false, 'a member added back is current again')
})
