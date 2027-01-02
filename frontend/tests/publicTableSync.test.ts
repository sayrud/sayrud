import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import test from 'node:test'
import ts from 'typescript'
import { watch } from 'vue'

import type { SyncReadApi, TableSnapshot } from '../src/api/bitable.ts'
import type { ProjectSocket } from '../src/collab/socket.ts'
import type { TableSync, TableSyncHooks } from '../src/collab/tableSync.ts'
import type { Action, Changeset } from '../src/collab/types.ts'
import { isEmptyValue } from '../src/utils/format.ts'
import { isRestricted } from '../src/utils/writers.ts'

const require = createRequire(import.meta.url)
function compile(path: string, dependencies: Record<string, unknown>) {
  const source = readFileSync(new URL(path, import.meta.url), 'utf8')
  const compiled = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText
  const module = { exports: {} }
  new Function('require', 'module', 'exports', compiled)((id: string) => dependencies[id] ?? require(id), module, module.exports)
  return module.exports
}
const model = compile('../src/collab/model.ts', { '@/utils/format': { isEmptyValue }, '@/utils/writers': { isRestricted } })
const { TableSync: Sync } = compile('../src/collab/tableSync.ts', {
  '@/api/bitable': { syncApi: new Proxy({}, { get: () => assert.fail('Public sync called a private read API') }) },
  '@/i18n': { t: (key: string) => key },
  './model': model,
}) as { TableSync: new (socket: ProjectSocket, project: string, table: string, hooks: TableSyncHooks, api: SyncReadApi) => TableSync }

type Marks = Awaited<ReturnType<Parameters<TableSync['reloadMarks']>[0]>>
const counts = (counts: Marks['counts'], attentions: Marks['attentions'] = {}, requests: Marks['requests'] = {}): Marks => ({ counts, attentions, requests })

function snapshot(rev = 1): TableSnapshot {
  return {
    rev,
    fields: [{ uid: 'field', tableUID: 'table', label: 'Title', type: 'text', metadata: {}, position: 0 }],
    views: [{ uid: 'view', tableUID: 'table', name: 'Grid', type: 'grid', config: {}, position: 0 }],
    records: [{ uid: 'record', tableUID: 'table', data: { field: rev }, updatedBy: { userId: rev } }],
  } as TableSnapshot
}
function changeset(rev: number, ...actions: Action[]): Changeset {
  return { tableUID: 'table', rev, signature: '', clientId: '', operations: actions.length ? [{ command: '', actions }] : [] }
}
function setValue(rev: number) {
  return changeset(rev, { action: 'record.set', recordUID: 'record', values: { field: rev } })
}
function socketFixture() {
  const handlers = new Map<string, Set<(data: unknown) => void>>()
  const sent: string[] = []
  let rev = 1
  const socket = {
    isOpen: true,
    on: (type: string, handler: (data: unknown) => void) => {
      if (!handlers.has(type)) handlers.set(type, new Set())
      handlers.get(type)!.add(handler)
      return () => handlers.get(type)?.delete(handler)
    },
    send: (type: string) => { sent.push(type); return true },
    request: async (type: string) => {
      sent.push(type)
      return { type: 'SUBSCRIBED', data: { rev } }
    },
  }
  return {
    socket: socket as unknown as ProjectSocket,
    sent,
    revision: (value: number) => { rev = value },
    emit: (type: string, data?: unknown) => { for (const handler of handlers.get(type) ?? []) handler(data) },
  }
}
function sourceFixture() {
  const calls: string[] = []
  let missing: Changeset[] = []
  // The records read back reflect the latest missing change, as the server does.
  let served = 9
  const api: SyncReadApi = {
    snapshot: async () => { calls.push('snapshot'); return snapshot() },
    changesets: async (_project, _table, since) => { calls.push(`changesets:${since}`); return missing },
    fields: async () => { calls.push('fields'); return snapshot().fields },
    views: async () => { calls.push('views'); return snapshot().views },
    fetchRecords: async (_project, _table, uids) => { calls.push(`records:${uids.join(',')}`); return snapshot(served).records },
  }
  return {
    api,
    calls,
    missing: (value: Changeset[]) => {
      missing = value
      served = [...value].reverse().find((cs) => cs.operations.length)?.rev ?? served
    },
  }
}
const settle = () => new Promise((resolve) => setImmediate(resolve))

test('public viewers apply incremental record, field and view changes in revision order without rereading the table', async () => {
  const socket = socketFixture()
  const source = sourceFixture()
  const sync = new Sync(socket.socket, 'project', 'table', { readOnly: true }, source.api)
  await sync.start()
  socket.emit('NEW_CHANGES', changeset(3, { action: 'field.set', fieldUID: 'field', field: { label: 'Updated title' } },
    { action: 'view.set', viewUID: 'view', view: { name: 'Updated view', config: { hiddenFields: ['field'] } } }))
  assert.equal(sync.fields.value[0]!.label, 'Title')
  socket.emit('NEW_CHANGES', setValue(2))
  assert.equal(sync.records.value[0]!.data.field, 2)
  assert.equal(sync.fields.value[0]!.label, 'Updated title')
  assert.equal(sync.views.value[0]!.name, 'Updated view')
  assert.deepEqual(sync.views.value[0]!.config, { hiddenFields: ['field'] })
  sync.submit([{ command: 'SetRecord', actions: [{ action: 'record.set', recordUID: 'record', values: { field: 99 } }] }])
  assert.equal(sync.records.value[0]!.data.field, 2)
  assert.equal(socket.sent.includes('USER_CHANGES'), false)
  assert.deepEqual(source.calls, ['snapshot'])
  sync.dispose()
})

test('reconnection catches up through changesets including filtered empty revisions', async () => {
  const socket = socketFixture()
  const source = sourceFixture()
  const sync = new Sync(socket.socket, 'project', 'table', { readOnly: true }, source.api)
  await sync.start()
  socket.emit('close')
  source.missing([changeset(2), setValue(3)])
  socket.revision(3)
  socket.emit('open')
  await settle()
  socket.emit('NEW_CHANGES', setValue(4))
  assert.equal(sync.records.value[0]!.data.field, 4)
  assert.deepEqual(source.calls, ['snapshot', 'changesets:1'], 'the missed changesets carry their writers, so no record is reloaded')
  sync.dispose()
})

test('a failed commit preserves inflight and queued edits and resends the original signature after reconnecting', async () => {
  const socket = socketFixture()
  const source = sourceFixture()
  const rejected: string[] = []
  const submissions: { signature: string; operations: Changeset['operations'] }[] = []
  let fail = true
  let rev = 1
  socket.socket.request = async <T>(type: string, data?: unknown) => {
    if (type === 'SUBSCRIBE') return { type: 'SUBSCRIBED', data: { rev } as T }
    assert.equal(type, 'USER_CHANGES')
    const submission = data as (typeof submissions)[number]
    submissions.push(submission)
    if (fail) throw new Error('Database unavailable; connection closed')
    return { type: 'ACCEPT_COMMIT', data: { rev: ++rev, signature: submission.signature } as T }
  }
  const sync = new Sync(socket.socket, 'project', 'table', { onReject: (message) => rejected.push(message) }, source.api)
  await sync.start()
  sync.submit(setValue(2).operations)
  await settle()
  socket.emit('close')
  sync.submit(setValue(3).operations)
  assert.equal(sync.pendingCount.value, 2)
  assert.equal(sync.records.value[0]!.data.field, 3)

  fail = false
  socket.emit('open')
  await settle()
  assert.equal(submissions.length, 3)
  assert.equal(submissions[1]!.signature, submissions[0]!.signature)
  assert.deepEqual(submissions[1]!.operations, submissions[0]!.operations)
  assert.notEqual(submissions[2]!.signature, submissions[0]!.signature)
  assert.deepEqual(submissions[2]!.operations, setValue(3).operations)
  assert.equal(sync.pendingCount.value, 0)
  assert.equal(sync.records.value[0]!.data.field, 3)
  assert.deepEqual(rejected, [])
  assert.deepEqual(source.calls, ['snapshot'])
  sync.dispose()
})

test('an explicit permission rejection clears pending edits and reloads the server snapshot', async () => {
  const socket = socketFixture()
  const source = sourceFixture()
  const rejected: string[] = []
  socket.socket.request = async <T>(type: string) => type === 'SUBSCRIBE'
    ? { type: 'SUBSCRIBED', data: { rev: 1 } as T }
    : { type: 'REJECT_COMMIT', data: { msg: 'No edit permission' } as T }
  const sync = new Sync(socket.socket, 'project', 'table', { onReject: (message) => rejected.push(message) }, source.api)
  await sync.start()
  sync.submit(setValue(2).operations)
  sync.submit(setValue(3).operations)
  await settle()
  assert.equal(sync.pendingCount.value, 0)
  assert.equal(sync.records.value[0]!.data.field, 1)
  assert.deepEqual(rejected, ['No edit permission'])
  assert.deepEqual(source.calls, ['snapshot', 'snapshot'])
  sync.dispose()
})

test('a change between the initial read and subscription is caught up incrementally', async () => {
  const socket = socketFixture()
  const source = sourceFixture()
  socket.revision(2)
  source.missing([setValue(2)])
  const sync = new Sync(socket.socket, 'project', 'table', { readOnly: true }, source.api)
  await sync.start()
  await settle()
  assert.equal(sync.records.value[0]!.data.field, 2)
  assert.deepEqual(source.calls, ['snapshot', 'changesets:1'])
  sync.dispose()
})

test('server changes reload only the dirty scopes and buffer newer operations until the read completes', async () => {
  const socket = socketFixture()
  const source = sourceFixture()
  let resolveRecords: (records: TableSnapshot['records']) => void = () => {}
  source.api.fetchRecords = async (_project, _table, uids) => {
    source.calls.push(`records:${uids.join(',')}`)
    return new Promise((resolve) => { resolveRecords = resolve })
  }
  const sync = new Sync(socket.socket, 'project', 'table', { readOnly: true }, source.api)
  await sync.start()
  socket.emit('NEW_CHANGES', changeset(2, { action: 'table.dirty', dirty: { fields: true, views: true, records: ['record'] } }))
  assert.equal(sync.refreshing.value, true)
  socket.emit('NEW_CHANGES', setValue(3))
  resolveRecords(snapshot(2).records)
  await settle()
  assert.equal(sync.records.value[0]!.data.field, 3)
  assert.equal(sync.refreshing.value, false)
  assert.deepEqual(source.calls, ['snapshot', 'fields', 'views', 'records:record'])
  sync.dispose()
})

test('catch-up reports lost access and a disposed viewer ignores pending record reads', async () => {
  const socket = socketFixture()
  const source = sourceFixture()
  const expired = new Error('Password grant expired')
  const failures: unknown[] = []
  source.api.changesets = async () => { throw expired }
  const sync = new Sync(socket.socket, 'project', 'table', { readOnly: true, onReadError: (error) => failures.push(error) }, source.api)
  await sync.start()
  socket.emit('close')
  socket.revision(2)
  socket.emit('open')
  await settle()
  assert.deepEqual(failures, [expired])

  let resolveRecords: (records: TableSnapshot['records']) => void = () => {}
  source.api.fetchRecords = () => new Promise((resolve) => { resolveRecords = resolve })
  socket.emit('NEW_CHANGES', changeset(2, { action: 'table.dirty', dirty: { records: ['record'] } }))
  sync.dispose()
  resolveRecords(snapshot(9).records)
  await settle()
  assert.equal(sync.records.value[0]!.data.field, 1)
  assert.equal(sync.refreshing.value, false)
})

test('the shared transport uses the generated public endpoints while retaining revision paging and record batching', async () => {
  const calls: string[] = []
  const s = snapshot()
  const endpoint = (name: string, data: unknown) => async (token: string, table: string) => {
    assert.equal(token, 'token')
    assert.equal(table, 'table')
    calls.push(name)
    return { data }
  }
  const client = {
    projects: new Proxy({}, { get: () => assert.fail('Shared transport called a private endpoint') }),
    shares: {
      getSharedSnapshot: endpoint('snapshot', s),
      listSharedFields: endpoint('fields', s.fields),
      listSharedViews: endpoint('views', s.views),
      listSharedChangesets: async (token: string, table: string, query: { since: number }) => {
        assert.equal(token, 'token')
        assert.equal(table, 'table')
        calls.push(`changesets:${query.since}`)
        return { data: { hasMore: query.since === 1, changesets: [changeset(query.since + 1)] } }
      },
      fetchSharedRecords: async (token: string, table: string, data: { uids: string[] }) => {
        assert.equal(token, 'token')
        assert.equal(table, 'table')
        calls.push(`records:${data.uids.length}`)
        return { data: data.uids.map((uid) => ({ ...s.records[0], uid })) }
      },
    },
  }
  const { createSyncApi } = compile('../src/api/bitable.ts', { './client': { client } }) as { createSyncApi: (token: string) => SyncReadApi }
  const api = createSyncApi('token')
  assert.deepEqual(await api.snapshot('project', 'table'), s)
  assert.deepEqual(await api.fields('project', 'table'), s.fields)
  assert.deepEqual(await api.views('project', 'table'), s.views)
  assert.deepEqual((await api.changesets('project', 'table', 1)).map((cs) => cs.rev), [2, 3])
  assert.equal((await api.fetchRecords('project', 'table', Array.from({ length: 1001 }, (_, i) => `rec${i}`))).length, 1001)
  assert.deepEqual(calls, ['snapshot', 'fields', 'views', 'changesets:1', 'changesets:2', 'records:1000', 'records:1'])
})

test('heartbeat detects a missing final notification without a later change or reconnect', async () => {
  const socket = socketFixture()
  const source = sourceFixture()
  const sync = new Sync(socket.socket, 'project', 'table', { readOnly: true }, source.api)
  await sync.start()
  source.missing([setValue(2)])
  socket.emit('PONG', { revisions: { table: 2 } })
  await settle()
  assert.equal(sync.records.value[0]!.data.field, 2)
  assert.deepEqual(source.calls, ['snapshot', 'changesets:1'])
  socket.emit('PONG', { revisions: { table: 2 } })
  await settle()
  assert.deepEqual(source.calls, ['snapshot', 'changesets:1'])
  sync.dispose()
})

test('everyone who starts the sync waits for the same loading', async () => {
  const source = sourceFixture()
  const sync = new Sync(socketFixture().socket, 'project', 'table', {}, source.api)
  await Promise.all([sync.start(), sync.start()])
  await sync.start()
  assert.deepEqual(source.calls, ['snapshot'])
  sync.dispose()

  const failing = new Sync(socketFixture().socket, 'project', 'table', {}, { ...source.api, snapshot: async () => { throw new Error('offline') } })
  for (const start of [failing.start(), failing.start()]) await assert.rejects(start, /offline/)
  failing.dispose()
})

test('waiting for the changes to be saved ends with them, with the table or after a while', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const start = async () => {
    const socket = socketFixture()
    let replyCommit: ((reply: unknown) => void) | undefined
    let rev = 1
    let lastSignature = ''
    const { request } = socket.socket
    Object.assign(socket.socket, {
      request: (type: string, data: { signature: string }) => {
        if (type !== 'USER_CHANGES') return request(type, data)
        lastSignature = data.signature
        return new Promise((resolve) => { replyCommit = resolve })
      },
    })
    const sync = new Sync(socket.socket, 'project', 'table', {}, sourceFixture().api)
    await sync.start()
    const save = () => {
      let result = 'waiting'
      sync.saved().then(() => { result = 'saved' }, (error: Error) => { result = error.message })
      return async () => { await settle(); return result }
    }
    const change = (value: number) => sync.submit([{ command: 'SetRecord', actions: [{ action: 'record.set', recordUID: 'record', values: { field: value } }] }])
    return {
      sync,
      save,
      change,
      acknowledge: () => replyCommit!({ type: 'ACCEPT_COMMIT', data: { rev: ++rev, signature: lastSignature } }),
      reject: (msg: string) => replyCommit!({ type: 'REJECT_COMMIT', data: { msg } }),
    }
  }

  const first = await start()
  assert.equal(await first.save()(), 'saved', 'there is nothing to save')
  first.change(1)
  first.change(2)
  const result = first.save()
  assert.equal(await result(), 'waiting')
  first.acknowledge()
  assert.equal(await result(), 'waiting', 'the second change comes after the first one')
  // A table which is not shown is disposed by another watcher as soon as it is saved.
  const stop = watch(first.sync.pendingCount, (n) => { if (!n) first.sync.dispose() }, { flush: 'sync' })
  first.acknowledge()
  assert.equal(await result(), 'saved')
  stop()

  const offline = await start()
  offline.change(1)
  const late = offline.save()
  t.mock.timers.tick(14_000)
  assert.equal(await late(), 'waiting')
  t.mock.timers.tick(1_000)
  assert.equal(await late(), 'collab.timeout')

  const left = await start()
  left.change(1)
  const closed = left.save()
  left.sync.dispose()
  assert.equal(await closed(), 'collab.disconnected')
  // A disposed sync with pending changes rejects at once instead of waiting for the timeout.
  assert.equal(await left.save()(), 'collab.disconnected')

  // A rejected commit fails saved with the server reason instead of looking saved.
  const refused = await start()
  refused.change(1)
  const rejected = refused.save()
  refused.reject('field locked')
  assert.equal(await rejected(), 'field locked')
})

test('the comment counts are read again after resubscribing without overwriting the counts told meanwhile', async () => {
  const socket = socketFixture()
  const source = sourceFixture()
  let resubscribed = 0
  const sync = new Sync(socket.socket, 'project', 'table', { readOnly: true, onResubscribed: () => resubscribed++ }, source.api)
  await sync.start()
  assert.equal(resubscribed, 0, 'the snapshot carries the counts of the first subscription')
  socket.emit('close')
  socket.emit('open')
  await settle()
  assert.equal(resubscribed, 1)

  let resolveCounts: (counts: Marks) => void = () => {}
  const reading = sync.reloadMarks(() => new Promise((resolve) => { resolveCounts = resolve }))
  sync.setComments('record', { count: 5 })
  resolveCounts(counts({ record: 2 }))
  await reading
  assert.equal(sync.records.value[0]!.commentCount, 5, 'a count told during the read is newer')
  await sync.reloadMarks(async () => counts({}))
  assert.equal(sync.records.value[0]!.commentCount, undefined, 'the records absent from the counts have no comments')

  let resolveOlder: (counts: Marks) => void = () => {}
  const older = sync.reloadMarks(() => new Promise((resolve) => { resolveOlder = resolve }))
  await sync.reloadMarks(async () => counts({ record: 3 }))
  resolveOlder(counts({ record: 1 }))
  await older
  assert.equal(sync.records.value[0]!.commentCount, 3, 'a read superseded by a later reconnection is ignored')

  // The pending question is kept the same way.
  const attention = { commentId: 7, askedUserIds: [1] }
  await sync.reloadMarks(async () => counts({ record: 3 }, { record: attention }))
  assert.deepEqual(sync.records.value[0]!.attention, attention)
  const before = sync.records.value
  sync.setComments('record', { count: 3, attention })
  assert.equal(sync.records.value, before, 'nothing changes')
  sync.setComments('record', { count: 3 })
  assert.equal(sync.records.value[0]!.attention, undefined, 'answered')

  // So is what has been asked for, apart from the comments.
  const request = { fieldUID: 'stage', actionUID: 'actStop', name: 'Stop', by: { userId: 1 }, createdAt: '2026-12-25T00:00:00Z' }
  await sync.reloadMarks(async () => counts({ record: 3 }, {}, { record: request }))
  assert.deepEqual([sync.records.value[0]!.request, sync.records.value[0]!.commentCount], [request, 3])
  const told = sync.reloadMarks(() => new Promise((resolve) => { resolveCounts = resolve }))
  sync.setRequest('record', undefined)
  resolveCounts(counts({ record: 4 }, {}, { record: request }))
  await told
  assert.deepEqual([sync.records.value[0]!.request, sync.records.value[0]!.commentCount], [undefined, 4], 'answered during the read, which still has the new count')
  sync.dispose()
})

test('both the live and the missed changesets carry the writer', async () => {
  const socket = socketFixture()
  const source = sourceFixture()
  const sync = new Sync(socket.socket, 'project', 'table', { readOnly: true }, source.api)
  await sync.start()
  socket.emit('NEW_CHANGES', { ...setValue(2), actor: { userId: 42 } })
  assert.deepEqual(sync.records.value[0]!.updatedBy, { userId: 42 })
  assert.deepEqual(source.calls, ['snapshot'], 'the live writer needs no reload')

  socket.emit('close')
  source.missing([{ ...setValue(3), actor: { userId: 3 } }, setValue(4)])
  socket.revision(4)
  socket.emit('open')
  await settle()
  await settle()
  assert.equal(sync.records.value[0]!.data.field, 4)
  assert.deepEqual(sync.records.value[0]!.updatedBy, { userId: 3 }, 'a changeset saved before the writers were recorded keeps the modifier')
  assert.deepEqual(source.calls, ['snapshot', 'changesets:2'])
  sync.dispose()
})

test('record refreshes keep comment events received during the read', async () => {
  const socket = socketFixture()
  const source = sourceFixture()
  const sync = new Sync(socket.socket, 'project', 'table', {}, source.api)
  await sync.start()

  let resolveRecords!: (records: TableSnapshot['records']) => void
  source.api.fetchRecords = () => new Promise((resolve) => { resolveRecords = resolve })
  socket.emit('NEW_CHANGES', changeset(2, { action: 'table.dirty', dirty: { records: ['record'] } }))
  sync.setComments('record', { count: 5 })
  const request = { fieldUID: 'stage', value: 'done', name: 'Done', by: { userId: 1 }, createdAt: '2026-12-25T00:00:00Z' }
  sync.setRequest('record', request)
  resolveRecords([{ ...snapshot(2).records[0]!, commentCount: 1 }])
  await settle()
  assert.equal(sync.records.value[0]!.data.field, 2)
  assert.equal(sync.records.value[0]!.commentCount, 5)
  assert.deepEqual(sync.records.value[0]!.request, request)

  let resolveSnapshot!: (value: TableSnapshot) => void
  source.api.snapshot = () => new Promise((resolve) => { resolveSnapshot = resolve })
  socket.emit('NEW_CHANGES', changeset(3, { action: 'table.dirty', dirty: { allRecords: true } }))
  sync.setComments('record', { count: 0 })
  sync.setComments('new-record', { count: 2 })
  const refreshed = snapshot(3)
  const old = { ...refreshed.records[0]!, commentCount: 5 }
  resolveSnapshot({ ...refreshed, records: [old, { ...old, uid: 'new-record', commentCount: 0 }] })
  await settle()
  assert.equal(sync.records.value[0]!.commentCount, undefined)
  assert.equal(sync.records.value[1]!.commentCount, 2)
  sync.dispose()
})
