import assert from 'node:assert/strict';
import test from 'node:test';
import { TranscriptIndex, transcriptText } from './transcript-index.ts';
import type { Message } from './types.ts';

test('tool scope keeps assistant prose separate from tool inputs and results', async () => {
  const message = { role: 'assistant', parts: [
    { type: 'text', data: { text: 'explanation' } },
    { type: 'tool_call', data: { name: 'view', input: 'file.txt' } },
    { type: 'tool_result', data: { content: 'hidden output', data: 'binary' } },
  ] } as Message;
  assert.equal(transcriptText(message, false), 'explanation');
  assert.equal(transcriptText(message, true), 'explanation\nview\nfile.txt\nhidden output');
  assert.equal(transcriptText({ ...message, role: 'tool' }, false), '');
  const index = new TranscriptIndex();
  for (const tools of [true, false, true]) {
    assert.deepEqual(await index.findMessages(['one'], { one: message }, 'hidden', tools), tools ? ['one'] : []);
  }
});

test('warm searches verify Unicode, short terms and long matches crossing blocks', async () => {
  const index = new TranscriptIndex();
  const text = 'x'.repeat(8191) + 'İstanbul\n' + 'long term '.repeat(8) + 'END';
  const read = () => text;
  for (const term of ['absent', 'İstanbul\n' + 'long term '.repeat(8), 'EN', 'x', 'long term '.repeat(8) + 'wrong']) {
    const expected = text.toLowerCase().includes(term.toLowerCase()) ? ['one'] : [];
    assert.deepEqual(await index.find(['one'], read, term), expected);
  }
});

test('unchanged non-candidates need no text reads and edits invalidate only their own hits', async () => {
  const index = new TranscriptIndex();
  const reads: string[] = [];
  const messages: Record<string, string> = { a: 'abc', b: 'needle' };
  const read = (id: string) => { reads.push(id); return messages[id]; };
  await index.find(['a'], read, 'absent');
  reads.length = 0;
  assert.deepEqual(await index.find(['a', 'b'], read, 'needle'), ['b']);
  assert.deepEqual(reads, ['b']);
  messages.a = 'NEEDLE';
  index.invalidate('a');
  assert.deepEqual(await index.find(['a', 'b'], read, 'needle'), ['a', 'b']);
  assert.deepEqual(reads, ['b', 'a']);
  index.clear();
  assert.deepEqual(await index.find(['a'], () => 'replacement', 'needle'), []);
});
