import assert from 'node:assert/strict'
import test from 'node:test'

import type { SLRecord } from '../src/types/bitable.ts'
import { resetDirectory, setMembers } from '../src/utils/directory.ts'
import { buildGroups, groupLabel, TableContext } from '../src/utils/engine.ts'
import { defaultValueOf, isEmptyValue, textToValue, valueToText } from '../src/utils/format.ts'
import { completeAddress, linkKind, linkLabel, linkOf, linkText, newLink, parseLink } from '../src/utils/links.ts'
import { markdownText } from '../src/utils/markdownText.ts'
import { recordTitle } from '../src/utils/recordTitle.ts'
import { checkFilters, checkFormulas, toField, user } from './fixtures.ts'

test('long text and link filters and sorting match the backend', () => checkFilters('text_filters.json'))

test('long text and link formulas match the backend', () => checkFormulas('text_formulas.json'))

const link = toField({ uid: 'fldLink0001', type: 'url', metadata: {} })
const notes = toField({ uid: 'fldNotes001', type: 'long_text', metadata: { default: '- [ ] todo' } })

test('links keep their titles when copied and pasted', () => {
  for (const value of [{ url: 'https://example.com' }, { url: 'https://example.com/(a)', title: 'A (b) [c]' }]) {
    assert.deepEqual(textToValue(link, valueToText(link, value)).value, value)
  }
  assert.deepEqual(parseLink(' www.example.com/a '), { url: 'https://www.example.com/a' })
  for (const text of ['', 'example', 'see https://example.com', 'javascript:alert(1)', '[x](javascript:alert(1))', 'ftp://example.com', 'https:///path']) {
    assert.equal(parseLink(text), null, text)
  }
  assert.equal(completeAddress('example.com/a'), 'https://example.com/a')
  assert.equal(completeAddress('example.com:8080?a=1'), 'https://example.com:8080?a=1')
  for (const text of ['', 'example', 'javascript:alert(1)', 'two words', 'mailto:ann@example.com', 'https://example.com']) assert.equal(completeAddress(text), text, 'the other texts are left as typed')
  assert.deepEqual(newLink('https://example.com', '  two\n lines '), { url: 'https://example.com', title: 'two lines' })
  assert.equal(newLink(`https://example.com/${'a'.repeat(2048)}`), null)
  for (const value of [null, 'https://example.com', { url: 'javascript:alert(1)' }, { url: 1 }, ['https://example.com']]) {
    assert.equal(linkOf(value), null, 'only stored links are shown as links')
    assert.equal(linkText(value), '')
  }
  assert.equal(isEmptyValue({ url: 'https://example.com' }), false)
})

test('links are recognized by their addresses', () => {
  const label = (url: string) => [linkKind(url), linkLabel({ url })]
  assert.deepEqual(label('https://github.com/acme/web.app/pull/42'), ['github_pr', 'acme/web.app#42'])
  assert.deepEqual(label('https://github.com/acme/app/pull/42/files#diff-1'), ['github_pr', 'acme/app#42'])
  assert.deepEqual(label('http://www.github.com/acme/app/issues/7?x=1'), ['github_issue', 'acme/app#7'])
  assert.deepEqual(label('https://github.com/acme/app/pull/42-notes'), ['github', 'github.com/acme/app/pull/42-notes'])
  assert.deepEqual(label('https://github.com/acme/app/'), ['github', 'github.com/acme/app'])
  assert.deepEqual(label('https://github.com.example.com/acme/app/pull/42'), ['web', 'github.com.example.com/acme/app/pull/42'])
  assert.deepEqual(label('https://example.com/?u=github.com/acme/app/pull/42'), ['web', 'example.com/?u=github.com/acme/app/pull/42'])
  for (const url of [
    'https://acme.slack.com/archives/C01/p1700000000',
    'https://applink.feishu.cn/client/message/link/open?token=x',
    'https://applink.larksuite.com/client/chat/open',
    'https://work.weixin.qq.com/u/x',
    'https://t.me/acme/1',
    'https://discord.com/channels/1/2/3',
    'https://teams.microsoft.com/l/message/1',
  ]) assert.equal(linkKind(url), 'chat', url)
  for (const url of ['https://slack.com/pricing', 'https://acme.feishu.cn/docx/x', 'https://notslack.com/archives/C01/']) assert.equal(linkKind(url), 'web', url)
  assert.equal(linkLabel({ url: 'https://github.com/acme/app/pull/42', title: 'Fix login' }), 'Fix login')
})

test('long texts are shown in the cells without the markup', () => {
  resetDirectory()
  setMembers([user(12, 'Ann', 'ann@example.com')])
  assert.equal(
    markdownText('# Plan\n\nSome **bold** `code` and [docs](https://example.com)\nnext line\n\n- one\n- [x] two\n  - nested\n\n3. three\n4. four\n\n> quoted\n\n```js\nconst a = 1\n```\n\n| a | b |\n| - | - |\n| 1 | 2 |\n\n---\n\n![shot](https://example.com/a.png)'),
    ['Plan', 'Some bold code and docs', 'next line', '• one', '☑ two', '• nested', '3. three', '4. four', 'quoted', 'const a = 1', 'a | b', '1 | 2', 'shot'].join('\n'),
  )
  assert.equal(markdownText('hi <@12> and <@99>', (id) => (id === 12 ? 'Ann' : '')), 'hi @Ann and @99')
  assert.equal(markdownText('<b>raw</b> & 1 < 2'), '<b>raw</b> & 1 < 2', 'the markup of other languages is text')
  assert.equal(markdownText(''), '')
  assert.ok(markdownText('word '.repeat(5000)).length <= 1000, 'only the beginning is parsed')

  assert.equal(defaultValueOf(notes), '- [ ] todo')
  assert.equal(textToValue(notes, ' # Title\n').value, ' # Title\n', 'the source is pasted as is')
  assert.equal(valueToText(notes, '# Title\n\ntext'), '# Title\n\ntext', 'and copied as is')
})

test('records are titled by the text shown for the primary field', () => {
  const record = (data: SLRecord['data']): SLRecord => ({ uid: 'rec1', tableUID: 'tbl', data, createdAt: '', updatedAt: '' })
  assert.equal(recordTitle(new TableContext([notes]), record({ [notes.uid]: '## Title\n\ntext' })), 'Title')
  assert.equal(recordTitle(new TableContext([link]), record({ [link.uid]: { url: 'https://github.com/acme/app/pull/42' } })), 'acme/app#42')
  assert.equal(recordTitle(new TableContext([link]), record({})), '')
  assert.equal(recordTitle(new TableContext([]), record({})), '')

  const ctx = new TableContext([link])
  const titled = { url: 'https://example.com', title: 'Docs' }
  const groups = buildGroups(ctx, [record({ [link.uid]: titled }), record({ [link.uid]: { ...titled } }), record({ [link.uid]: { url: 'https://example.com' } })], [{ fieldUID: link.uid }])
  assert.deepEqual(groups.map((g) => [groupLabel(g), g.records.length]), [['Docs', 2], ['example.com', 1]])
})
