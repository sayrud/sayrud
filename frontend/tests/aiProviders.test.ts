import assert from 'node:assert/strict'
import test from 'node:test'

import { AI_FORMATS, AI_PROVIDERS, aiRequestURL, findAIProvider } from '../src/utils/aiProviders.ts'

test('provider recognition ignores whitespace and trailing slashes but preserves custom endpoints', () => {
  for (const provider of AI_PROVIDERS) {
    assert.equal(findAIProvider(` ${provider.baseURL}/// `)?.id, provider.id)
    assert.equal(findAIProvider(`${provider.baseURL}/chat/completions`), undefined)
  }
  assert.equal(findAIProvider(''), undefined)
  assert.equal(findAIProvider('https://api.example.com/v1'), undefined)
  assert.equal(findAIProvider('https://api.openai.com.evil.example/v1'), undefined)
  assert.equal(findAIProvider('https://api.openai.com/v1?proxy=1'), undefined)
})

test('the address of the requests follows the API', () => {
  assert.deepEqual(AI_FORMATS.map(({ id }) => aiRequestURL(' https://api.example.com/v1/ ', id)), [
    'https://api.example.com/v1/chat/completions',
    'https://api.example.com/v1/responses',
    'https://api.example.com/v1/messages',
  ])
  // The vendors give the address for Anthropic without the version.
  assert.equal(aiRequestURL('https://api.deepseek.com/anthropic', 'anthropic_messages'), 'https://api.deepseek.com/anthropic/v1/messages')
  for (const { id } of AI_FORMATS) assert.equal(aiRequestURL('  ', id), '')
})
