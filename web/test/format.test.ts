import assert from 'node:assert/strict';
import { test } from 'node:test';

import { modelParts, modelVersion, shortModelName } from '../src/lib/format.ts';

test('splits a label into family, tag and connection', () => {
  assert.deepEqual(modelParts('deepseek/deepseek-r1:free (API · OpenRouter)'), { family: 'deepseek/deepseek-r1', tag: ':free', via: ' (API · OpenRouter)' });
  assert.deepEqual(modelParts('qwen3:8b'), { family: 'qwen3', tag: ':8b', via: '' });
  assert.deepEqual(modelParts('claude-haiku-5-5 (abo)'), { family: 'claude-haiku-5-5', tag: '', via: ' (abo)' });
});

test('a short name keeps the connection', () => {
  assert.equal(shortModelName('gpt-oss:120b (API · OpenAI)'), 'gpt-oss (API · OpenAI)');
});

test('an Ollama digest shortens, a served model id stays whole', () => {
  assert.equal(modelVersion('3a40c32f1450b8380412898385b0e00df5d6d2d801dd192ca1acb7e735cd050e'), '3a40c32f1450');
  assert.equal(modelVersion('gpt-5-2025-08-07'), 'gpt-5-2025-08-07');
});
