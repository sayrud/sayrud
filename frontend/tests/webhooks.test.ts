import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

import {
  WEBHOOK_EVENT_TYPES,
  canResume,
  isValidWebhookURL,
  normalizeEventTypes,
  selectedEventTypes,
  webhookHost,
  webhookStatusColor,
} from '../src/utils/webhooks.ts'

test('webhook URLs follow the server rules', () => {
  for (const url of ['https://example.com/hook', 'http://127.0.0.1:8080/x?y=1', '  https://example.com  ']) {
    assert.equal(isValidWebhookURL(url), true, url)
  }
  for (const url of ['', 'ftp://example.com', 'https://user:pass@example.com', 'https://example.com/#frag', 'example.com', `https://example.com/${'a'.repeat(2048)}`]) {
    assert.equal(isValidWebhookURL(url), false, url)
  }
})

test('every event type of the backend can be chosen', () => {
  const source = readFileSync(new URL('../../internal/db/project_events.go', import.meta.url), 'utf8')
  assert.deepEqual([...WEBHOOK_EVENT_TYPES].sort(), [...source.matchAll(/^\tEvent\w+ += "(\w+\.\w+)"$/gm)].map((m) => m[1]).sort())
})

test('selecting all the event types saves empty to deliver everything', () => {
  assert.deepEqual(normalizeEventTypes([...WEBHOOK_EVENT_TYPES]), [])
  assert.deepEqual(normalizeEventTypes(['comment.created', 'record.created', 'file.created']), ['record.created', 'comment.created'])
  assert.deepEqual(selectedEventTypes([]), [...WEBHOOK_EVENT_TYPES])
  assert.deepEqual(selectedEventTypes(['record.deleted', 'file.created']), ['record.deleted'])
})

test('webhook statuses', () => {
  assert.equal(webhookStatusColor('active'), 'green')
  assert.equal(webhookStatusColor('failing'), 'orange')
  assert.equal(webhookStatusColor('paused'), 'gray')
  assert.equal(webhookStatusColor('disabled'), 'red')
  assert.equal(canResume('active'), false)
  for (const status of ['failing', 'paused', 'disabled'] as const) assert.equal(canResume(status), true)
})

test('webhook hosts', () => {
  assert.equal(webhookHost('https://hooks.example.com:8443/a?b'), 'hooks.example.com:8443')
  assert.equal(webhookHost('not a url'), 'not a url')
})
