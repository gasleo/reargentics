const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { Hub } = require('../src/hub');

const tmp = () => fs.mkdtempSync(path.join(os.tmpdir(), 'rv-'));

test('a browser message wakes the waiting agent', async () => {
  const hub = new Hub({ dir: tmp() });
  const waiting = hub.waitForAgent(5000);
  hub.add({ from: 'user', text: 'hello' });
  const messages = await waiting;
  assert.deepStrictEqual(messages.map((m) => m.text), ['hello']);
  assert.strictEqual(hub.pendingForAgent().length, 0);
});

test('agent messages do not wake the agent', async () => {
  const hub = new Hub({ dir: tmp() });
  hub.add({ from: 'agent', text: 'does that work?', choices: ['Yes', 'No'] });
  assert.deepStrictEqual(await hub.waitForAgent(50), []);
});

test('what arrived with nobody waiting is delivered on the next wait', async () => {
  const hub = new Hub({ dir: tmp() });
  hub.add({ from: 'user', text: 'one' });
  hub.add({ from: 'user', text: 'two' });
  const messages = await hub.waitForAgent(50);
  assert.deepStrictEqual(messages.map((m) => m.text), ['one', 'two']);
});

test('history and delivery cursor survive a restart', () => {
  const dir = tmp();
  const a = new Hub({ dir });
  a.add({ from: 'user', text: 'read' });
  a.takeForAgent();
  a.add({ from: 'user', text: 'pending' });
  a.setFocus({ paso: '01', parte: 'routing' });

  const b = new Hub({ dir });
  assert.strictEqual(b.messages.length, 2);
  assert.deepStrictEqual(b.pendingForAgent().map((m) => m.text), ['pending']);
  assert.deepStrictEqual(b.focus, { paso: '01', parte: 'routing' });
  assert.strictEqual(b.add({ from: 'agent', text: 'sigue' }).id, 3);
});

test('a malformed history line does not hide the others', () => {
  const dir = tmp();
  fs.writeFileSync(path.join(dir, 'messages.jsonl'), '{"id":1,"from":"user","text":"ok"}\n{roto\n');
  assert.strictEqual(new Hub({ dir }).messages.length, 1);
});

test('rejects empty messages and unknown senders', () => {
  const hub = new Hub({ dir: tmp() });
  assert.throws(() => hub.add({ from: 'user', text: '  ' }));
  assert.throws(() => hub.add({ from: 'other', text: 'x' }));
});
