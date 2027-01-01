import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import ts from 'typescript'
import * as vue from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'

import type { CommentAttention } from '../src/api/api.ts'
import type { RecordComment } from '../src/api/comments.ts'
import * as attentions from '../src/utils/attention.ts'
import { resetDirectory, setMembers } from '../src/utils/directory.ts'
import { user } from './fixtures.ts'

const { askedNames, attentionLabel, canAnswer } = attentions

const attention = (patch: Partial<CommentAttention> = {}): CommentAttention => ({
  options: [{ id: 'a', title: 'Plan A' }, { id: 'b', title: 'Plan B' }, { id: 'c', title: 'Plan C' }],
  status: 'pending',
  ...patch,
})
const question = (patch: Partial<CommentAttention> = {}) => ({ id: 1, author: { userId: 3 }, attention: attention(patch) }) as RecordComment

test('a question is answered by the members asked, or by anyone but its author', (t) => {
  setMembers([user(1, 'Ann', 'ann@example.com'), user(2, 'Bob', 'bob@example.com'), user(3, 'Agent', 'agent@bots.invalid', true)])
  t.after(() => resetDirectory())
  const allowed = (id: number | undefined, patch?: Partial<CommentAttention>) => canAnswer(question(patch), id)
  assert.equal(allowed(1), true)
  assert.equal(allowed(1, { askedUserIds: [] }), true)
  assert.equal(allowed(1, { askedUserIds: [1, 2] }), true)
  assert.equal(allowed(1, { askedUserIds: [2] }), false)
  assert.equal(allowed(3), false, 'the bot does not answer itself')
  assert.equal(allowed(undefined), false)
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

test('an unsent answer is kept for when the question is shown again, apart for each user', (t) => {
  const source = readFileSync(new URL('../src/components/record/AttentionCard.vue', import.meta.url), 'utf8')
  const script = compileScript(parse(source).descriptor, { id: 'attention-card-test' })
  const code = ts.transpileModule(script.content, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText
  const auth = vue.reactive({ user: { id: 1 } })
  const modules: Record<string, unknown> = {
    vue,
    'vue-i18n': { useI18n: () => ({ t: (key: string) => key }) },
    '@/stores/auth': { useAuthStore: () => auth },
    '@/utils/attention': attentions,
  }
  interface Card {
    draft: vue.ComputedRef<attentions.AnswerDraft>
    write: (patch: Partial<attentions.AnswerDraft>) => void
    choose: (id: string) => void
  }
  const module = { exports: {} as { default: { setup: (props: object, context: object) => Card } } }
  new Function('require', 'module', 'exports', code)((id: string) => modules[id] ?? {}, module, module.exports)
  t.after(() => attentions.answerDrafts.clear())
  const answers: unknown[] = []
  const show = (comment: RecordComment) => {
    const scope = vue.effectScope()
    t.after(() => scope.stop())
    return scope.run(() => module.exports.default.setup({ comment }, { expose: () => {}, emit: (_: string, ...answer: unknown[]) => answers.push(answer) }))!
  }

  const card = show(question({ multiple: true, allowText: true }))
  card.choose('a')
  card.choose('b')
  card.choose('a')
  card.write({ text: 'soon' })
  assert.deepEqual(show(question({ multiple: true, allowText: true })).draft.value, { chosen: ['b'], text: 'soon' })
  assert.deepEqual(show({ ...question(), id: 2 }).draft.value, { chosen: [], text: '' })
  auth.user = { id: 2 }
  assert.deepEqual(card.draft.value, { chosen: [], text: '' })
  assert.deepEqual(answers, [])
  show(question()).choose('c')
  assert.deepEqual(answers, [[['c'], '']], 'a single choice is the answer')
})
