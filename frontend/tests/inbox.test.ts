import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test, { type TestContext } from 'node:test'
import { createPinia } from 'pinia'
import ts from 'typescript'
import * as vue from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'

import type { RecordComment } from '../src/api/comments.ts'
import type { InboxFilter, InboxItem, InboxNotice, InboxReason, InboxRecord, InboxResp } from '../src/api/inbox.ts'
import type { useInboxStore } from '../src/stores/inbox.ts'
import * as directory from '../src/utils/directory.ts'
import { loadModule, settle } from './baseStore.ts'
import { user } from './fixtures.ts'

const { nextTick, reactive, shallowRef } = vue

const notice = (recordUID: string, patch: Partial<InboxNotice> = {}): InboxNotice => ({
  type: 'mentioned', projectUID: 'prj', tableUID: 'tbl', recordUID, title: recordUID, actor: 'Ann', text: 'hi', ...patch,
})

function fixture(t: TestContext) {
  const listeners: (() => void)[] = []
  const document = { visibilityState: 'visible', addEventListener: (_: string, fn: () => void) => listeners.push(fn) }
  const previous = Object.getOwnPropertyDescriptor(globalThis, 'document')
  Object.defineProperty(globalThis, 'document', { configurable: true, value: document })
  t.after(() => previous ? Object.defineProperty(globalThis, 'document', previous) : Reflect.deleteProperty(globalThis, 'document'))

  const sockets: Socket[] = []
  class Socket {
    handlers = new Map<string, (data?: unknown) => void>()
    closed = false
    constructor(readonly path: string) { sockets.push(this) }
    on(type: string, handler: (data?: unknown) => void) { this.handlers.set(type, handler) }
    connect() {}
    close() { this.closed = true }
    emit(type: string, data?: unknown) { this.handlers.get(type)!(data) }
  }
  const auth = reactive({ user: { id: 1 } as { id: number } | null })
  /** What is in the inbox on the server, the keys are the records and the values whether they need an action. */
  const server = new Map<string, boolean>()
  const calls: string[] = []
  const route = shallowRef<{ name: string; meta: { inbox?: number } }>({ name: 'base', meta: { inbox: 52 } })
  const pushed: unknown[] = []
  const toasts: { id: string; title: string; footer: () => { props: { onClick: () => void } } }[] = []
  const { useInboxStore: use } = loadModule<{ useInboxStore: typeof useInboxStore }>('../src/stores/inbox.ts', {
    '@arco-design/web-vue': { Button: 'button', Notification: { info: (toast: (typeof toasts)[number]) => toasts.push(toast), remove: () => {}, clear: () => { toasts.length = 0 } } },
    '@/api/inbox': {
      inboxApi: {
        count: async () => {
          calls.push('count')
          await settle()
          return { count: server.size, unread: [...server].filter(([, action]) => !action).map(([recordUID]) => ({ tableUID: 'tbl', recordUID })) }
        },
        done: async (record?: InboxRecord, read = false) => {
          calls.push(`done:${record?.recordUID}:${read}`)
          for (const [uid, action] of server) if ((!record || record.recordUID === uid) && !(action && (read || !record))) server.delete(uid)
        },
      },
    },
    '@/collab/socket': { ServerSocket: Socket },
    '@/i18n': { t: (key: string) => key },
    '@/router': { default: { currentRoute: route, push: (to: unknown) => pushed.push(to), replace: (to: unknown) => pushed.push(to) } },
    '@/stores/auth': { useAuthStore: () => auth },
    '@/utils/inbox': { reasonText: (type: string, name: string) => `${type} by ${name}` },
  })
  const store = use(createPinia())
  t.after(() => store.$dispose())
  const idle = async () => { for (let i = 0; i < 6; i++) await settle() }
  const show = (state: string) => {
    document.visibilityState = state
    for (const fn of listeners) fn()
  }
  return { store, sockets, auth, server, calls, route, pushed, toasts, idle, show }
}

test('the inbox follows the signed-in user', async (t) => {
  const { store, sockets, auth, server, calls, idle } = fixture(t)
  assert.equal(sockets[0]!.path, '/inbox/ws')
  server.set('rec1', false).set('rec2', true)
  sockets[0]!.emit('open')
  await idle()
  assert.equal(store.count, 2)
  assert.deepEqual([...store.unread], ['tbl/rec1'])
  assert.equal(store.version, 1)

  // The changes in a row are read once more at the end instead of one by one.
  calls.length = 0
  for (let i = 0; i < 5; i++) sockets[0]!.emit('INBOX', {})
  await idle()
  assert.deepEqual(calls, ['count', 'count'])

  auth.user = null
  await nextTick()
  assert.equal(sockets[0]!.closed, true)
  assert.equal(store.count, 0)
  assert.equal(store.unread.size, 0)
  auth.user = { id: 2 }
  await nextTick()
  assert.equal(sockets.length, 2)
})

test('new notifications are shown unless the user sees them anyway', async (t) => {
  const { store, sockets, pushed, toasts, idle, show } = fixture(t)
  const receive = async (data: unknown) => {
    toasts.length = 0
    sockets[0]!.emit('INBOX', data)
    await idle()
    return toasts.map((toast) => toast.title)
  }
  assert.deepEqual(await receive({}), [], 'something is taken out')
  assert.deepEqual(await receive({ notices: [notice('rec1'), notice('rec2', { type: 'asked' })] }), ['mentioned by Ann', 'asked by Ann'])
  toasts[1]!.footer().props.onClick()
  assert.deepEqual(pushed.pop(), { name: 'base', params: { projectUID: 'prj', tableUID: 'tbl' }, query: { record: 'rec2' } })
  assert.equal((await receive({ notices: [notice('rec1')], more: 4 })).length, 1)
  toasts[0]!.footer().props.onClick()
  assert.equal(pushed.length, 0)
  assert.equal(store.drawer, true, 'there are more of them in the drawer')
  await nextTick()
  assert.equal(toasts.length, 0, 'they would cover the drawer')
  assert.deepEqual(await receive({ notices: [notice('rec2')] }), [])
  store.drawer = false

  store.viewing = { tableUID: 'tbl', recordUID: 'rec1' }
  assert.deepEqual(await receive({ notices: [notice('rec1'), notice('rec2')] }), ['mentioned by Ann'])
  assert.equal(toasts[0]!.id, 'inbox-tbl/rec2-mentioned')
  show('hidden')
  assert.deepEqual(await receive({ notices: [notice('rec2')] }), [])
})

test('the drawer opens only on the pages with the button of the inbox', async (t) => {
  const { store, sockets, auth, route, pushed, toasts, idle } = fixture(t)
  store.drawer = true
  route.value = { name: 'home', meta: { inbox: 56 } }
  await nextTick()
  assert.equal(store.drawer, true, 'it stays open from one page to the other')
  route.value = { name: 'settings-profile', meta: {} }
  await nextTick()
  assert.equal(store.drawer, false)
  sockets[0]!.emit('INBOX', { notices: [notice('rec1')], more: 1 })
  await idle()
  toasts[0]!.footer().props.onClick()
  assert.equal(store.drawer, false)
  assert.deepEqual(pushed.pop(), { name: 'inbox' })

  // The link of the emails.
  route.value = { name: 'inbox', meta: { inbox: 56 } }
  await nextTick()
  assert.equal(store.drawer, true)
  assert.deepEqual(pushed.pop(), { name: 'home' })
  auth.user = null
  await nextTick()
  assert.equal(store.drawer, false)
})

test('what is new in the open record is read at once', async (t) => {
  const { store, sockets, server, calls, idle, show } = fixture(t)
  const reads = () => calls.filter((c) => c.startsWith('done')).splice(0)
  server.set('rec1', false).set('rec2', true).set('rec3', false)
  sockets[0]!.emit('open')
  await idle()
  store.viewing = { tableUID: 'tbl', recordUID: 'rec1' }
  await idle()
  assert.deepEqual(reads(), ['done:rec1:true'])
  assert.equal(store.count, 2)
  store.viewing = { tableUID: 'tbl', recordUID: 'rec2' }
  await idle()
  assert.equal(reads().length, 1, 'a question stays until it is answered')

  // Nobody is reading on a hidden page.
  store.viewing = { tableUID: 'tbl', recordUID: 'rec4' }
  show('hidden')
  server.set('rec4', false)
  sockets[0]!.emit('INBOX', { notices: [notice('rec4')] })
  await idle()
  assert.equal(reads().length, 1)
  show('visible')
  await idle()
  assert.deepEqual(reads(), ['done:rec1:true', 'done:rec4:true'])

  await store.done()
  assert.deepEqual([...server.keys()], ['rec2'])
  assert.equal(store.count, 1)
})

const reason = (patch: Partial<InboxReason> = {}): InboxReason => ({ type: 'mentioned', unread: true, createdAt: '2026-12-01T08:00:00Z', ...patch })
const item = (recordUID: string, ...reasons: InboxReason[]): InboxItem => ({
  projectUID: 'prj', projectName: 'Project', tableUID: 'tbl', tableName: 'Tasks', recordUID, title: recordUID, reasons: reasons.length ? reasons : [reason()],
})
const page = (uids: string[], total = uids.length): InboxResp => ({ items: uids.map((uid) => item(uid)), total, users: [], workflows: [] })

/** An element inside the ones with the classes. */
interface Target {
  closest: (selector: string) => unknown
}
const inside = (...selectors: string[]): { target: Target } => ({ target: { closest: (selector) => selector.split(', ').find((s) => selectors.includes(s)) ?? null } })

interface Drawer {
  tab: vue.Ref<InboxFilter>
  items: vue.Ref<InboxItem[]>
  total: vue.Ref<number>
  loading: vue.Ref<boolean>
  entries: vue.ComputedRef<{ reason: InboxReason; others: InboxReason[] }[]>
  answering: vue.Ref<number>
  more: () => void
  markRead: (item?: InboxItem) => Promise<void>
  onEscape: (e: { target: Target }) => void
  onPointerDown: (e: { target: Target }) => void
  label: (reason: InboxReason) => string | undefined
  isPending: (reason: InboxReason) => boolean
  answer: (item: InboxItem, question: RecordComment, optionIds: string[], text: string) => Promise<void>
}

/** Runs the drawer with a fake server, whose answers to the lists are given by respond. */
function openDrawer(t: TestContext, answer: (...args: unknown[]) => Promise<unknown> = async () => ({})) {
  const source = readFileSync(new URL('../src/components/common/InboxDrawer.vue', import.meta.url), 'utf8')
  const script = compileScript(parse(source).descriptor, { id: 'inbox-drawer-test' })
  const code = ts.transpileModule(script.content, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText
  const lists: string[] = []
  const responses: { resolve: (page: InboxResp) => void; reject: (err: Error) => void }[] = []
  const messages: string[] = []
  const inbox = reactive({ version: 0, drawer: true, viewing: null as InboxRecord | null, unread: new Set(), refreshed: 0, marked: [] as unknown[] })
  let generated = 0
  const modules: Record<string, unknown> = {
    vue: { ...vue, onMounted: () => {}, onBeforeUnmount: () => {} },
    'vue-i18n': { useI18n: () => ({ t: (key: string) => key }) },
    'vue-router': { useRoute: () => ({ meta: { inbox: 52 } }), useRouter: () => ({}) },
    '@arco-design/web-vue': { Message: { error: (message: string) => messages.push(message), success: (message: string) => messages.push(message) } },
    '@/api/comments': { commentsApi: { answer } },
    '@/api/inbox': {
      inboxApi: {
        list: (query: { filter: string; limit: number; offset: number }) => {
          lists.push(`${query.filter} ${query.offset}+${query.limit}`)
          return new Promise((resolve, reject) => responses.push({ resolve, reject }))
        },
      },
    },
    '@/stores/inbox': {
      keyOf: (record: InboxRecord) => `${record.tableUID}/${record.recordUID}`,
      useInboxStore: () => Object.assign(inbox, {
        refresh: async () => void inbox.refreshed++,
        done: async (record?: InboxItem) => { inbox.marked.push(record?.recordUID); throw new Error('offline') },
      }),
    },
    '@/utils/attention': { attentionLabel: ({ status }: { status: string }) => status },
    '@/utils/directory': directory,
    '@/utils/id': { uuid: () => `key-${++generated}` },
    '@/utils/reports': { reportLabel: ({ outcome }: { outcome: string }) => `ended ${outcome}` },
  }
  const module = { exports: {} as { default: { setup: (props: object, context: object) => Drawer } } }
  new Function('require', 'module', 'exports', code)((id: string) => modules[id] ?? {}, module, module.exports)
  const scope = vue.effectScope()
  t.after(() => scope.stop())
  const drawer = scope.run(() => module.exports.default.setup({}, { expose: () => {} }))!
  const respond = async (page: InboxResp | Error, at = responses.length - 1) => {
    if (page instanceof Error) responses[at]!.reject(page)
    else responses[at]!.resolve(page)
    await settle()
  }
  return { drawer, inbox, lists, messages, respond, shown: () => drawer.items.value.map((x) => x.recordUID) }
}

test('the drawer reads the notifications page by page and again when they change', async (t) => {
  const { drawer, inbox, lists, messages, respond, shown } = openDrawer(t)
  assert.deepEqual(lists.splice(0), ['all 0+20'])
  await respond(page(['a', 'b'], 3))
  assert.deepEqual(shown(), ['a', 'b'])
  drawer.more()
  assert.deepEqual(lists.splice(0), ['all 2+20'])
  await respond(page(['b', 'c'], 3))
  assert.deepEqual(shown(), ['a', 'b', 'c'], 'a record moved to the next page is shown once')

  // Another table may have a record with the same UID.
  drawer.more()
  assert.deepEqual(lists.splice(0), ['all 3+20'])
  await respond({ ...page(['a'], 4), items: [{ ...item('a'), tableUID: 'other' }] })
  assert.deepEqual(shown(), ['a', 'b', 'c', 'a'])

  inbox.version++
  await nextTick()
  assert.deepEqual(lists.splice(0), ['all 0+20'])
  assert.equal(drawer.loading.value, false, 'the ones shown stay meanwhile')
  await respond(page(Array.from({ length: 150 }, (_, i) => `r${i}`), 200))
  inbox.version++
  await nextTick()
  assert.deepEqual(lists.splice(0), ['all 0+100'], 'at most 100 are read at once')

  // The answer for the previous tab comes late.
  drawer.tab.value = 'unread'
  await nextTick()
  assert.deepEqual(lists.splice(0), ['unread 0+20'])
  assert.deepEqual(shown(), [])
  await respond(page(['late']), 3)
  assert.deepEqual(shown(), [])
  assert.equal(drawer.loading.value, true)
  await respond(page(['new']))
  assert.deepEqual(shown(), ['new'])

  drawer.tab.value = 'mentioned'
  await nextTick()
  assert.deepEqual(lists.splice(0), ['mentioned 0+20'])
  await respond(new Error('offline'))
  assert.deepEqual(messages.splice(0), ['offline'])
  assert.equal(drawer.loading.value, false)
})

test('the drawer tells who and what each notification is about', async (t) => {
  directory.resetDirectory(1)
  t.after(() => directory.resetDirectory())
  const { drawer, inbox, messages, respond } = openDrawer(t)
  const question = (status: string) => reason({ type: 'asked', comment: { attention: { status } } as RecordComment })
  await respond({
    items: [item('a', question('pending'), reason({ type: 'waiting', stageName: 'Review', unread: false })), item('b', question('answered'))],
    total: 2,
    users: [user(7, 'Ann', 'ann@example.com')],
    workflows: [{ id: 5, name: 'Nightly' }],
  })
  const [first, second] = drawer.entries.value
  assert.equal(drawer.isPending(first!.reason), true)
  assert.deepEqual(first!.others.map(drawer.label), ['Review'])
  assert.equal(drawer.isPending(second!.reason), false)
  assert.equal(drawer.label(second!.reason), 'answered')
  assert.equal(drawer.label(reason({ type: 'ended', comment: { report: { status: 'ended', outcome: 'completed' } } as RecordComment })), 'ended completed')
  assert.equal(drawer.label(reason()), undefined)

  assert.equal(directory.userName(7), 'Ann')
  assert.equal(directory.workflowName(5), 'Nightly')
  assert.equal(directory.userOf(7), undefined, 'the directory of the open project does not change')
  directory.resetDirectory(1)
  assert.equal(directory.userName(7), 'Ann', 'nor do the names with the project')

  await drawer.markRead(drawer.items.value[1])
  await drawer.markRead()
  assert.deepEqual(inbox.marked, ['b', undefined])
  assert.deepEqual(messages, ['offline', 'offline'])

})

test('the drawer closes on Esc and on a click elsewhere, but not along with the record opened from it', (t) => {
  let focused = 0
  Object.defineProperty(globalThis, 'document', { configurable: true, value: { querySelector: () => ({ focus: () => focused++ }) } })
  t.after(() => Reflect.deleteProperty(globalThis, 'document'))
  const { drawer, inbox } = openDrawer(t)
  const closes = (act: () => void) => {
    inbox.drawer = true
    act()
    return !inbox.drawer
  }
  assert.equal(closes(() => drawer.onEscape(inside('.inbox-drawer'))), true)
  assert.equal(focused, 1, 'the button of the inbox gets the focus back')
  assert.equal(closes(() => drawer.onEscape(inside('.inbox-drawer', 'textarea'))), false, 'while an answer is being typed')
  assert.equal(closes(() => drawer.onPointerDown(inside('.inbox-drawer'))), false)
  assert.equal(closes(() => drawer.onPointerDown(inside('.inbox-badge'))), false, 'the button closes it itself')
  assert.equal(closes(() => drawer.onPointerDown(inside('.grid'))), true)
  assert.equal(focused, 1, 'the focus goes to what is clicked')
  inbox.viewing = { tableUID: 'tbl', recordUID: 'a' }
  assert.equal(closes(() => drawer.onEscape(inside('.inbox-drawer'))), false)
  assert.equal(closes(() => drawer.onPointerDown(inside('.record-modal'))), false)
})

test('a question is answered in the drawer, and a retry reuses the key', async (t) => {
  const sent: unknown[][] = []
  let fail = true
  const { drawer, inbox, messages } = openDrawer(t, async (...args) => {
    sent.push(args)
    if (fail) throw new Error('offline')
  })
  const question = { id: 9 } as RecordComment
  const first = drawer.answer(item('a'), question, ['yes'], '')
  void drawer.answer(item('b'), { id: 10 } as RecordComment, ['no'], '')
  assert.equal(drawer.answering.value, 9)
  await first
  fail = false
  await drawer.answer(item('a'), question, ['yes'], '')
  await drawer.answer(item('a'), question, ['yes'], 'soon')
  assert.deepEqual(sent, [
    ['prj', 'tbl', 'a', { attentionId: 9, optionIds: ['yes'] }, 'key-1'],
    ['prj', 'tbl', 'a', { attentionId: 9, optionIds: ['yes'] }, 'key-1'],
    ['prj', 'tbl', 'a', { attentionId: 9, optionIds: ['yes'], text: 'soon' }, 'key-2'],
  ])
  assert.deepEqual(messages, ['offline', 'attention.answered', 'attention.answered'])
  assert.equal(inbox.refreshed, 3, 'it may have been answered by someone else')
  assert.equal(drawer.answering.value, 0)
})
