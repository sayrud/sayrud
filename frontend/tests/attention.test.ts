import assert from 'node:assert/strict'
import test from 'node:test'

import type { CommentAttention } from '../src/api/api.ts'
import type { RecordComment } from '../src/api/comments.ts'
import { askedNames, attentionLabel, canAnswer } from '../src/utils/attention.ts'
import { resetDirectory, setMembers } from '../src/utils/directory.ts'
import { user } from './fixtures.ts'

const attention = (patch: Partial<CommentAttention> = {}): CommentAttention => ({
  options: [{ id: 'a', title: 'Plan A' }, { id: 'b', title: 'Plan B' }, { id: 'c', title: 'Plan C' }],
  status: 'pending',
  ...patch,
})
const question = (patch: Partial<CommentAttention> = {}) => ({ id: 1, author: { userId: 3 }, attention: attention(patch) }) as RecordComment

test('a question is answered by the members asked, or by anyone but its author', (t) => {
  const members = [user(1, 'Ann', 'ann@example.com'), user(2, 'Bob', 'bob@example.com'), user(3, 'Agent', 'agent@bots.invalid', true)]
  t.after(() => resetDirectory())
  const allowed = (id: number, patch?: Partial<CommentAttention>) => {
    resetDirectory(id)
    setMembers(members)
    return canAnswer(question(patch))
  }
  assert.equal(allowed(1), true)
  assert.equal(allowed(1, { askedUserIds: [] }), true)
  assert.equal(allowed(1, { askedUserIds: [1, 2] }), true)
  assert.equal(allowed(1, { askedUserIds: [2] }), false)
  assert.equal(allowed(3), false, 'the bot does not answer itself')
  assert.equal(allowed(0), false)
  assert.equal(askedNames([1, 9, 2]), 'Annwriters.separatorBob', 'the unknown users are skipped')
  assert.equal(askedNames(undefined), '')
})

test('the state of a question tells the answer and who gave it', (t) => {
  resetDirectory(1)
  setMembers([user(1, 'Ann', 'ann@example.com')])
  t.after(() => resetDirectory())
  assert.equal(attentionLabel(attention()), 'attention.pending')
  assert.equal(attentionLabel(attention({ status: 'answered', answerOptionIds: ['c', 'a'], resolvedBy: { userId: 1 } })), 'attention.answered · Plan Awriters.separatorPlan C · Ann')
  assert.equal(attentionLabel(attention({ status: 'answered', resolvedBy: { userId: 1 } })), 'attention.answered · Ann', 'answered by a text')
  assert.equal(attentionLabel(attention({ status: 'withdrawn', resolvedBy: { userId: 1 } })), 'attention.withdrawn')
})
