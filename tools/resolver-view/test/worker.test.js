const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { createServer } = require('../src/server');
const { mergeEvents, recortarSalida } = require('../web/worker');

// Fake step.exe: echoes its args as JSON, or fails as FAKE_MODE says.
const fake = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'rv-fake-')), 'step.js');
fs.writeFileSync(fake, `
const mode = process.env.FAKE_MODE || '';
if (mode === 'none') { console.error('no worker runs for JMS2-1'); process.exit(1); }
if (mode === 'boom') { console.error('transcript unreadable'); process.exit(2); }
console.log(JSON.stringify({ step: '08-implementar', attempt: 1, attempts: 1, finished: false, events: [], total: 0, stderr: '', args: process.argv.slice(2) }));
`);

async function start() {
  const wf = fs.mkdtempSync(path.join(os.tmpdir(), 'rv-wf-'));
  fs.writeFileSync(path.join(wf, 'workflow.json'), JSON.stringify({ title: 't', steps: [{ id: '00', slug: 'intake', name: 'Intake', applies: 'always' }] }));
  const context = { profile: 'acme', backlog: fs.mkdtempSync(path.join(os.tmpdir(), 'rv-bk-')), workflow: wf, data: fs.mkdtempSync(path.join(os.tmpdir(), 'rv-d-')) };
  const { server } = createServer({ dir: fs.mkdtempSync(path.join(os.tmpdir(), 'rv-st-')), context, codexRoot: os.tmpdir(), stepBin: [process.execPath, fake], token: 'secret' });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  const base = `http://127.0.0.1:${server.address().port}`;
  return { server, get: (route, t = 'secret') => fetch(`${base}${route}`, { headers: { 'x-resolver-token': t } }) };
}

test('/api/worker passes the filters to step.exe log', async (t) => {
  const { server, get } = await start();
  t.after(() => server.close());
  const res = await get('/api/worker?k=JMS2-8242&step=08&attempt=2&since=5');
  assert.strictEqual(res.status, 200);
  assert.deepStrictEqual((await res.json()).args, ['log', '--ticket', 'JMS2-8242', '--profile', 'acme', '--step', '08', '--attempt', '2', '--since', '5', '--json']);
  assert.deepStrictEqual((await (await get('/api/worker?k=ABC-1')).json()).args, ['log', '--ticket', 'ABC-1', '--profile', 'acme', '--json']);
});

test('/api/worker validates its parameters and the token', async (t) => {
  const { server, get } = await start();
  t.after(() => server.close());
  for (const q of ['', 'k=a%20b', 'k=..%2Fx', 'k=A-1&step=8', 'k=A-1&step=abc', 'k=A-1&attempt=-1', 'k=A-1&since=x', 'k=A-1&attempt=']) assert.strictEqual((await get(`/api/worker?${q}`)).status, 400, q);
  assert.strictEqual((await get('/api/worker?k=A-1&step=08b')).status, 200);
  assert.strictEqual((await get('/api/worker?k=A-1', 'other')).status, 401);
});

test('/api/worker: no runs is not an error, other failures are 502', async (t) => {
  const { server, get } = await start();
  t.after(() => server.close());
  process.env.FAKE_MODE = 'none';
  assert.deepStrictEqual(await (await get('/api/worker?k=A-1')).json(), { none: true });
  process.env.FAKE_MODE = 'boom';
  const res = await get('/api/worker?k=A-1');
  assert.strictEqual(res.status, 502);
  assert.match((await res.json()).error, /transcript unreadable/);
  delete process.env.FAKE_MODE;
});

test('mergeEvents replaces from the returned start and appends the rest', () => {
  const prev = [{ id: 0 }, { id: 1 }, { id: 2, pending: true }];
  // since=3 answered from the first pending event (index 2): 2 events up to total 4.
  assert.deepStrictEqual(mergeEvents(prev, { total: 4, events: [{ id: 2 }, { id: 3 }] }), [{ id: 0 }, { id: 1 }, { id: 2 }, { id: 3 }]);
  assert.deepStrictEqual(mergeEvents(prev, { total: 3, events: [] }), prev);
  assert.deepStrictEqual(mergeEvents([], { total: 2, events: [{ id: 0 }, { id: 1 }] }), [{ id: 0 }, { id: 1 }]);
  assert.deepStrictEqual(mergeEvents(prev, { total: 1, events: [{ id: 'x' }] }), [{ id: 'x' }]);
});

test('recortarSalida keeps the first and last 3 lines unless opened', () => {
  const out = Array.from({ length: 10 }, (_, i) => `l${i}`).join('\n');
  const r = recortarSalida(out, false);
  assert.ok(r.recortado);
  assert.strictEqual(r.lines, 10);
  assert.strictEqual(r.text, 'l0\nl1\nl2\n… 4 more lines …\nl7\nl8\nl9');
  assert.strictEqual(recortarSalida(out, true).text, out);
  assert.strictEqual(recortarSalida('a\nb', false).recortado, false);
});
