import assert from 'node:assert/strict'
import test from 'node:test'

import { durationText } from '../src/utils/duration.ts'

test('lengths of time are shown in their largest unit', () => {
  const shown = (locale: string) => [0, 59, 60 * 59, 3_600, 3_600 * 23.94, 86_400 * 1.46, 86_400 * 12].map((s) => durationText(s, locale).replace(/\u00a0/g, ' '))
  assert.deepEqual(shown('en'), ['0 minutes', '1 minute', '59 minutes', '1 hour', '23.9 hours', '1.5 days', '12 days'])
  assert.deepEqual(shown('zh-CN'), ['0分钟', '1分钟', '59分钟', '1小时', '23.9小时', '1.5天', '12天'])
  assert.deepEqual(shown('ru').slice(-3), ['23,9 часа', '1,5 дня', '12 дней'])
})
