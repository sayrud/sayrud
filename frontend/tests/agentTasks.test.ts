import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

import type { CommentReport } from '../src/api/api.ts'
import type { RecordComment } from '../src/api/comments.ts'
import type { QueryFilter, SingleSelectMetadata, SLField, SLView } from '../src/types/bitable.ts'
import { resetDirectory, setMembers } from '../src/utils/directory.ts'
import { filterConditions, joinConditions, queryRecords, TableContext } from '../src/utils/engine.ts'
import { defaultValueOf, textToValue } from '../src/utils/format.ts'
import { cleanActions, recordActions } from '../src/utils/recordActions.ts'
import { foldProgress } from '../src/utils/reports.ts'
import { agentTaskTable, blankTable, TASK_OUTCOMES, TASK_STAGES } from '../src/utils/tableTemplates.ts'
import { defaultViewConfig } from '../src/utils/view.ts'
import { newBaseStore, record, settle } from './baseStore.ts'
import { toField, user } from './fixtures.ts'

const ME = 1
const BOT = 3
const fieldsOf = (content: ReturnType<typeof agentTaskTable>) => content.fields.map((f, i): SLField => ({ ...toField({ uid: f.uid, type: f.type, metadata: f.metadata as unknown as Record<string, unknown> }, i), label: f.label, role: f.role }))

test('the template has the fields and the options which the reports write', () => {
  const fixture = JSON.parse(readFileSync(new URL('../../internal/db/testdata/agent_task.json', import.meta.url), 'utf8')) as {
    roles: Record<string, string>
    stages: string[]
    outcomes: Record<string, string>
  }
  assert.deepEqual(Object.values(TASK_STAGES), fixture.stages)
  assert.deepEqual(TASK_OUTCOMES, fixture.outcomes)
  const { fields } = agentTaskTable()
  assert.deepEqual(Object.fromEntries(fields.filter((f) => f.role).map((f) => [f.role, f.type])), fixture.roles)
  const optionsOf = (role: string) => (fields.find((f) => f.role === role)!.metadata as SingleSelectMetadata).options!.map((o) => o.uid)
  assert.deepEqual(optionsOf('stage'), fixture.stages)
  assert.deepEqual(optionsOf('outcome'), Object.values(fixture.outcomes))
  for (const role of ['stage', 'outcome', 'report', 'ended_at']) assert.deepEqual(fields.find((f) => f.role === role)!.writers, ['bot', 'workflow'], role)
  assert.equal(new Set(fields.map((f) => f.label)).size, fields.length)
  assert.equal(fields[0]!.type, 'text', 'the first field titles the tasks')
})

test('a task offers the actions of its stage', () => {
  const fields = fieldsOf(agentTaskTable())
  const stage = fields.find((f) => f.role === 'stage')!
  const offered = (option: string | null) => recordActions(fields, { data: { [stage.uid]: option } }).map(({ field, action }) => {
    assert.equal(field, stage)
    return action.uid
  })
  assert.deepEqual(Object.fromEntries(Object.entries(TASK_STAGES).map(([name, option]) => [name, offered(option)])), {
    queued: ['actStop', 'actReevaluate'],
    working: ['actStop'],
    answer: ['actStop'],
    review: ['actStop', 'actReevaluate'],
    blocked: ['actStop', 'actRetry'],
    failed: ['actStop', 'actRetry'],
    waiting: ['actStop'],
    ended: ['actReevaluate'],
  })
  assert.deepEqual(offered(null), [])
  const actions = (stage.metadata as SingleSelectMetadata).actions!
  assert.deepEqual(actions.map((a) => !!a.confirm), [true, false, false], 'only stopping is asked about')
  assert.equal(recordActions([{ ...stage, type: 'multi_select' }], { data: {} }).length, 0)
  assert.equal(recordActions([{ ...stage, metadata: { ...stage.metadata, actions: [{ uid: 'a', name: 'Any' }] } as SingleSelectMetadata }], { data: {} }).length, 1, 'offered with any option')
  assert.deepEqual(cleanActions([{ uid: 'a', name: ' Stop ', icon: 'stop', confirm: ' ', options: [] }]), [{ uid: 'a', name: 'Stop', icon: 'stop' }])
})

test('the views of the template list the tasks waiting for the user, the open and the ended ones', (t) => {
  resetDirectory(ME)
  setMembers([user(ME, 'Ann', 'ann@example.com'), user(2, 'Bob', 'bob@example.com'), user(BOT, 'Agent', 'agent@bots.invalid', true)])
  t.after(() => resetDirectory())
  const content = agentTaskTable(BOT)
  const fields = fieldsOf(content)
  const uid = (role: string) => fields.find((f) => f.role === role)!.uid
  const task = (name: string, stage: string, people: { requester?: number[]; watchers?: number[] }) =>
    record(name, { [uid('stage')]: stage, [uid('requester')]: people.requester ?? null, [uid('watchers')]: people.watchers ?? null })
  const tasks = [
    task('queued', TASK_STAGES.queued, { requester: [ME] }),
    task('asked', TASK_STAGES.answer, { requester: [ME] }),
    task('watched', TASK_STAGES.review, { requester: [2], watchers: [2, ME] }),
    task('others', TASK_STAGES.failed, { requester: [2], watchers: [2] }),
    task('ended', TASK_STAGES.ended, { requester: [ME] }),
  ]
  const ctx = new TableContext(fields, ME)
  const shown = content.views.map((v) => queryRecords(ctx, tasks, v.config).map((r) => r.uid))
  assert.deepEqual(shown, [['asked', 'watched'], ['queued', 'asked', 'watched', 'others'], ['ended']])
  assert.deepEqual(content.views.map((v) => v.type), ['grid', 'kanban', 'grid'])

  // A new task is given to the bot by the user creating it.
  const defaults = Object.fromEntries(fields.map((f) => [f.role ?? f.label, defaultValueOf(f)]).filter(([, v]) => v !== null))
  assert.deepEqual(defaults, { stage: TASK_STAGES.queued, agent: [BOT], requester: [ME] })
  assert.equal(defaultValueOf(fieldsOf(agentTaskTable()).find((f) => f.role === 'agent')!), null)
})

test('member fields only take the members allowed', (t) => {
  resetDirectory(ME)
  setMembers([user(ME, 'Ann', 'ann@example.com'), user(BOT, 'Ann', 'agent@bots.invalid', true)])
  t.after(() => resetDirectory())
  const field = (metadata: object) => toField({ uid: 'fldMember01', type: 'member', metadata: { multiple: true, ...metadata } })
  assert.deepEqual(textToValue(field({ botsOnly: true }), 'ann@example.com, Ann').value, [BOT])
  assert.deepEqual(textToValue(field({}), 'ann@example.com, Ann').value, [ME])
  assert.deepEqual(defaultValueOf(field({ default: [BOT, '@me', 9, ME] })), [BOT, ME], 'the ones who left are skipped')
  assert.deepEqual(defaultValueOf(field({ default: ['@me', BOT], botsOnly: true })), [BOT])
  assert.equal(defaultValueOf(field({ default: [ME, BOT], multiple: false })), null)
})

test('the progress reports of an agent fold into the last one of each run', () => {
  let id = 0
  const comment = (status?: CommentReport['status'], extra: Partial<RecordComment> = {}) =>
    ({ id: ++id, kind: status ? 'report' : 'comment', author: { userId: BOT }, body: '', mentions: [], ...(status && { report: { status } }), ...extra }) as RecordComment
  const shape = (roots: RecordComment[], opened: number[] = []) =>
    foldProgress(roots, new Set(opened)).map((e) => ('run' in e ? `${e.open ? 'open' : 'fold'} ${e.count}` : e.comment.id))

  const roots = [comment(), comment('progress'), comment('progress'), comment('progress'), comment('ready'), comment('progress')]
  assert.deepEqual(shape(roots), [1, 'fold 2', 4, 5, 6])
  assert.deepEqual(shape(roots, [2]), [1, 'open 2', 2, 3, 4, 5, 6])
  assert.deepEqual(shape([...roots, comment('progress')]), [1, 'fold 2', 4, 5, 'fold 1', 7])

  id = 0
  const reply = { id: 99 } as RecordComment
  assert.deepEqual(shape([comment('progress'), comment('progress', { replies: [reply] }), comment('progress')]), [1, 2, 3], 'the ones discussed stay')
  id = 0
  assert.deepEqual(shape([comment('progress'), comment('progress', { author: { userId: 4 } })]), [1, 2], 'each agent has its own')
  assert.deepEqual(shape([]), [])
})

test('conditions join into a filter with alternatives', () => {
  const [a, b, c] = ['fldA', 'fldB', 'fldC'].map((fieldUID): QueryFilter => ({ fieldUID, operation: 'eq', value: '1' }))
  assert.deepEqual(joinConditions([a!]), a)
  const filter = joinConditions([a!, b!, c!])!
  assert.deepEqual(filter, { ...a, or: [b, c] })
  assert.deepEqual(joinConditions(filterConditions(filter)), filter)
  assert.equal(joinConditions([]), undefined)
})

test('a table is created from the template, and its views follow the fields', async (t) => {
  const { store, submitted, syncs } = newBaseStore(t, {})
  await store.openProject('project')
  const actions = () => submitted.splice(0).flatMap((o) => o.actions)

  await store.createTable('Tasks', agentTaskTable(BOT))
  const added = actions()
  const stage = added.find((a) => a.field?.role === 'stage')!
  assert.deepEqual(stage.field!.writers, ['bot', 'workflow'])
  assert.deepEqual(added.map((a) => a.action), [...Array.from({ length: 11 }, () => 'field.add'), ...Array.from({ length: 3 }, () => 'view.add')])
  await store.createTable('Blank')
  const blank = actions()
  assert.equal(blank.filter((a) => a.action === 'record.add').length, blankTable().records)
  assert.equal(blank.filter((a) => a.action === 'field.add').length, 3)

  // Deleting a field drops its conditions, the alternatives stay.
  await store.openTable('Tasks')
  const sync = syncs.findLast((s) => s.tableUID === 'Tasks')!
  const [title, first, second, third] = ['fldTitle001', 'fldFirst001', 'fldSecond01', 'fldThird001'].map((uid) => toField({ uid, type: 'text', metadata: {} }))
  const is = (field?: SLField): QueryFilter => ({ fieldUID: field!.uid, operation: 'eq', value: '1' })
  sync.fields.value = [title!, first!, second!, third!]
  sync.views.value = [{ uid: 'view', config: defaultViewConfig({ filter: [{ ...is(first), or: [is(second), is(third)] }, is(first), { ...is(second), or: [is(first)] }] }) } as SLView]
  await settle()
  await store.deleteField(first!.uid)
  const view = actions().find((a) => a.action === 'view.set')!.view!
  assert.deepEqual((view.config as { filter: QueryFilter[] }).filter, [{ ...is(second), or: [is(third)] }, is(second)])
})
