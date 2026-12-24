import assert from 'node:assert/strict'
import test, { type TestContext } from 'node:test'
import { createPinia } from 'pinia'
import { nextTick, reactive } from 'vue'

import type { InboxNotice, InboxRecord } from '../src/api/inbox.ts'
import type { useInboxStore } from '../src/stores/inbox.ts'
import { loadModule, settle } from './baseStore.ts'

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
  const route = { name: 'base' }
  const pushed: unknown[] = []
  const toasts: { id: string; title: string; footer: () => { props: { onClick: () => void } } }[] = []
  const { useInboxStore: use } = loadModule<{ useInboxStore: typeof useInboxStore }>('../src/stores/inbox.ts', {
    '@arco-design/web-vue': { Button: 'button', Notification: { info: (toast: (typeof toasts)[number]) => toasts.push(toast), remove: () => {} } },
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
    '@/router': { default: { currentRoute: { value: route }, push: (to: unknown) => pushed.push(to) } },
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
  const { store, sockets, route, pushed, toasts, idle, show } = fixture(t)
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
  assert.deepEqual(pushed.pop(), { name: 'inbox' })

  store.viewing = { tableUID: 'tbl', recordUID: 'rec1' }
  assert.deepEqual(await receive({ notices: [notice('rec1'), notice('rec2')] }), ['mentioned by Ann'])
  assert.equal(toasts[0]!.id, 'inbox-tbl/rec2-mentioned')
  route.name = 'inbox'
  assert.deepEqual(await receive({ notices: [notice('rec2')] }), [])
  route.name = 'home'
  show('hidden')
  assert.deepEqual(await receive({ notices: [notice('rec2')] }), [])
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
