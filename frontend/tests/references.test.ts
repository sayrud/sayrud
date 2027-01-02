import assert from 'node:assert/strict'
import test from 'node:test'
import { effectScope, nextTick, ref, type ComputedRef } from 'vue'

import type { RecordReference } from '../src/api/api.ts'
import { isReference } from '../src/utils/links.ts'
import { loadModule } from './baseStore.ts'

const SITE = 'https://sayrud.example.com'
const linkOf = (record: string) => `${SITE}/base/prj/tbl?record=${record}&ref=signature`

test('only the signed links to the records of this site are looked up', () => {
  assert.equal(isReference(linkOf('rec'), SITE), true)
  for (const url of [`${SITE}/base/prj/tbl?record=rec`, `${SITE}/base/prj/tbl?ref=signature`, `${SITE}/inbox?record=rec&ref=signature`, linkOf('rec').replace('sayrud.', 'other.'), `${SITE}.evil.com/base/a/b?record=rec&ref=x`]) {
    assert.equal(isReference(url, SITE), false, url)
  }
})

test('the links of a page are looked up together, and again after a while', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now: 1_000_000 })
  const requests: string[][] = []
  let stage = 'Working'
  let online = true
  const auth = { user: { id: 1 } as unknown }
  const { useReference } = loadModule<{ useReference: (url: () => string) => ComputedRef<RecordReference | null> }>('../src/composables/useReference.ts', {
    '@/api/client': { client: { references: { resolveReferences: async ({ links }: { links: string[] }) => {
      requests.push(links)
      if (!online) throw new Error('offline')
      return { data: links.filter((link) => !link.includes('gone')).map((link) => ({ link, title: link.slice(-20, -14), stage: { uid: 'x', name: stage, color: 1 } })) }
    } } } },
    '@/stores/auth': { useAuthStore: () => auth },
    '@/utils/links': { isReference: (url: string) => isReference(url, SITE) },
  })
  const scope = effectScope()
  t.after(() => scope.stop())
  const shown = (url: string) => scope.run(() => useReference(() => url))!
  const wait = async (ms: number) => {
    t.mock.timers.tick(ms)
    for (let i = 0; i < 5; i++) await Promise.resolve()
  }

  const [first, second, gone, plain] = [linkOf('recOne'), linkOf('recTwo'), linkOf('gone'), 'https://example.com'].map(shown)
  const again = shown(linkOf('recOne'))
  assert.equal(first!.value, null)
  await wait(20)
  assert.deepEqual(requests, [[linkOf('recOne'), linkOf('recTwo'), linkOf('gone')]])
  assert.deepEqual([first, second, again, gone, plain].map((r) => r!.value?.stage?.name), ['Working', 'Working', 'Working', undefined, undefined])

  // A cell shown later uses what is known, until it is a minute old.
  stage = 'Done'
  assert.equal(shown(linkOf('recOne')).value?.stage?.name, 'Working')
  await wait(59_000)
  assert.equal(requests.length, 1)
  await wait(1_000)
  shown(linkOf('recOne'))
  await wait(20)
  assert.equal(first!.value?.stage?.name, 'Done')
  online = false
  await wait(60_000)
  shown(linkOf('recOne'))
  await wait(20)
  assert.equal(requests.length, 3)
  assert.equal(first!.value?.stage?.name, 'Done', 'kept while offline')

  // A changed link is looked up, many of them in several requests, and nothing for the visitors.
  online = true
  requests.length = 0
  const url = ref(linkOf('recOne'))
  const moving = scope.run(() => useReference(() => url.value))!
  url.value = linkOf('recSix')
  await nextTick()
  for (let i = 0; i < 100; i++) shown(linkOf(`many${i}`))
  await wait(20)
  await wait(1)
  assert.deepEqual(requests.map((links) => links.length), [100, 1])
  assert.equal(moving.value?.link, linkOf('recSix'))
  auth.user = null
  shown(linkOf('visitor'))
  await wait(20)
  assert.equal(requests.length, 2)
})
