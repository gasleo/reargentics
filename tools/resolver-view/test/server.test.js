const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { createServer } = require('../src/server');

const tmp = (prefix) => fs.mkdtempSync(path.join(os.tmpdir(), prefix));

const intake = { step: '00-intake', ticket: 'ABC-1', answers: {}, global_confidence: 0.9, artifact: { steps: ['08'] } };

async function start({ files = {}, workflow = { title: 't', steps: [{ id: '00', slug: 'intake', name: 'Intake', applies: 'always' }, { id: '08', slug: 'implement', name: 'Implement', applies: 'code' }] } } = {}) {
  const dir = tmp('rv-state-');
  const wf = tmp('rv-wf-');
  const backlog = tmp('rv-backlog-');
  const data = tmp('rv-data-');
  fs.writeFileSync(path.join(wf, 'workflow.json'), JSON.stringify(workflow));
  for (const [rel, content] of Object.entries(files)) {
    const file = path.join(backlog, rel);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, typeof content === 'string' ? content : JSON.stringify(content));
  }
  const context = { profile: 'acme', backlog, workflow: wf, data };
  const { server, token } = createServer({ dir, context, codexRoot: tmp('rv-codex-'), token: 'secret' });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  const base = `http://127.0.0.1:${server.address().port}`;
  const call = (method, route, body, t = token) =>
    fetch(`${base}${route}`, { method, headers: { 'Content-Type': 'application/json', 'x-resolver-token': t }, body: body && JSON.stringify(body) });
  return { server, call, wf, data, backlog };
}

test('the API requires the token', async (t) => {
  const { server, call } = await start();
  t.after(() => server.close());
  assert.strictEqual((await call('GET', '/api/state', null, 'other')).status, 401);
  assert.strictEqual((await call('POST', '/api/messages', { text: 'x' }, '')).status, 401);
  assert.strictEqual((await call('GET', '/api/health', null, '')).status, 200);
});

test('a browser POST reaches the agent wait', async (t) => {
  const { server, call } = await start();
  t.after(() => server.close());
  const waiting = call('GET', '/api/agent/wait?timeout=5000').then((r) => r.json());
  await call('POST', '/api/messages', { text: 'Yes', replyTo: 1 });
  const { messages } = await waiting;
  assert.strictEqual(messages[0].text, 'Yes');
  assert.strictEqual(messages[0].replyTo, 1);
});

test('the state includes the workflow and the agent messages', async (t) => {
  const { server, call } = await start();
  t.after(() => server.close());
  await call('POST', '/api/agent/say', { text: 'does that work?', choices: ['Yes', 'No'] });
  const state = await (await call('GET', '/api/state')).json();
  assert.strictEqual(state.model.model.titulo, 't');
  assert.deepStrictEqual(state.messages[0].choices, ['Yes', 'No']);
});

test('an invalid workflow keeps the last good version and reports the error', async (t) => {
  const { server, call, wf } = await start();
  t.after(() => server.close());
  fs.writeFileSync(path.join(wf, 'workflow.json'), '{ broken');
  await new Promise((r) => setTimeout(r, 400));
  const state = await (await call('GET', '/api/state')).json();
  assert.strictEqual(state.model.model.titulo, 't');
  assert.match(state.model.error, /workflow\.json/);
});

test('the API returns the ticket state', async (t) => {
  const { server, call } = await start({ files: { 'ABC-1/resolver/00-intake.json': intake } });
  t.after(() => server.close());
  assert.deepStrictEqual((await (await call('GET', '/api/tickets')).json()).tickets.map((x) => x.key), ['ABC-1']);
  assert.strictEqual((await (await call('GET', '/api/ticket?k=ABC-1')).json()).actual, '08');
  assert.strictEqual((await call('GET', '/api/ticket?k=..%2Fx')).status, 400);
});
