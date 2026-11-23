const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { spawnSync } = require('child_process');
const { readTicket, ticketState } = require('../src/ticket');
const { normalize } = require('../src/workflow');
const { projectLoop, loopLines } = require('../src/loops');

const CLI = path.join(__dirname, '..', 'src', 'cli.js');
const step = (id, slug) => ({ id, slug, name: slug, model: 'fast', effort: 'low', budget: { context: 90000, calls: 20 } });
const workflow = {
  title: 't',
  steps: [step('00', 'intake'), step('01', 'plan'), step('02', 'code'), step('03', 'review')],
  loops: [{ id: 'build', implement: '02', review: ['03'], max_iterations: 3 }],
};

const loopFile = {
  loop: 'build',
  iteration: 2,
  max_iterations: 3,
  phase: 'review',
  findings: [
    { id: 'F10', source: 'review:03', severity: 'blocker', status: 'open', issue: 'last one' },
    { id: 'F3', source: 'review:03', severity: 'blocker', status: 'addressed', issue: 'The handler swallows the error and returns 200 for a failed save, hiding it from the caller entirely' },
    { id: 'F4', source: 'review:03', severity: 'major', status: 'open', issue: 'not a blocker' },
    { id: 'F5', source: 'check:unit', severity: 'blocker', status: 'closed', issue: 'closed one' },
  ],
  history: [
    { iteration: 1, checks: [{ id: 'unit', status: 'fail' }], open_blockers: ['F5'] },
    { iteration: 2, checks: [{ id: 'unit', status: 'pass' }, { id: 'lint', status: 'fail' }], open_blockers: [] },
  ],
  escalation: 'max iterations',
};

function fixture(files) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'rv-loop-'));
  for (const [rel, content] of Object.entries(files)) {
    const file = path.join(root, 'backlog', rel);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, JSON.stringify(content));
  }
  fs.mkdirSync(path.join(root, 'wf'));
  fs.writeFileSync(path.join(root, 'wf', 'workflow.json'), JSON.stringify(workflow));
  return root;
}

const contracts = {
  'ABC-1/resolver/00-intake.json': { step: '00-intake', ticket: 'ABC-1', answers: {}, gates: {} },
  'ABC-1/resolver/01-plan.json': { step: '01-plan', ticket: 'ABC-1', answers: {}, gates: {} },
};

test('projectLoop keeps the last checks and the blockers the engine counts, in order', () => {
  const l = projectLoop(loopFile);
  assert.deepStrictEqual(l.checks, [{ id: 'unit', status: 'pass' }, { id: 'lint', status: 'fail' }]);
  assert.deepStrictEqual(l.bloqueantes.map((b) => b.id), ['F3', 'F10']);
  assert.strictEqual(l.fase, 'review');
  assert.strictEqual(l.escalacion, 'max iterations');
});

test('loopLines: title, checks, blockers cut at 70 characters and at 5, escalation', () => {
  const many = { ...loopFile, findings: Array.from({ length: 7 }, (_, i) => ({ id: `F${i + 1}`, severity: 'blocker', status: 'open', issue: 'x'.repeat(100) })) };
  const lines = loopLines(projectLoop(many));
  assert.strictEqual(lines[0], 'loop build · iteration 2/3 · phase review');
  assert.strictEqual(lines[1], '  checks: unit pass, lint fail');
  assert.strictEqual(lines.filter((l) => l.startsWith('    F')).length, 5);
  assert.strictEqual(lines[3], `    F1 ${'x'.repeat(70)}`);
  assert.ok(lines.includes('    … 2 more'));
  assert.strictEqual(lines.at(-1), '  escalation: max iterations');
});

test('the loop file is not read as a step contract and marks its steps', () => {
  const root = fixture({ ...contracts, 'ABC-1/resolver/loop-build.json': loopFile });
  const t = readTicket(path.join(root, 'backlog'), 'ABC-1');
  assert.strictEqual(t.contratos.length, 2);
  const s = ticketState(normalize(workflow), 'ABC-1', t);
  assert.deepStrictEqual(s.pasos.map((p) => p.bucle), [null, null, 'build', 'build']);
  assert.strictEqual(s.bucles.length, 1);
  assert.ok(!s.avisos.some((a) => /loop/.test(a.donde)));
});

test('the next step in a loop that is not accepted reads step loop', () => {
  const root = fixture({ ...contracts, 'ABC-1/resolver/loop-build.json': loopFile });
  const s = ticketState(normalize(workflow), 'ABC-1', readTicket(path.join(root, 'backlog'), 'ABC-1'));
  assert.strictEqual(s.actual, '02');
  assert.strictEqual(s.accionSiguiente, 'step loop --ticket ABC-1');
  // no loop file yet: still not accepted
  const bare = fixture(contracts);
  assert.strictEqual(ticketState(normalize(workflow), 'ABC-1', readTicket(path.join(bare, 'backlog'), 'ABC-1')).accionSiguiente, 'step loop --ticket ABC-1');
});

test('an accepted loop has no loop action, and a plain next step has none either', () => {
  const accepted = { ...loopFile, phase: 'accepted', escalation: '' };
  const done = { ...contracts, 'ABC-1/resolver/02-code.json': { step: '02-code', ticket: 'ABC-1', gates: {} }, 'ABC-1/resolver/loop-build.json': accepted };
  const s = ticketState(normalize(workflow), 'ABC-1', readTicket(path.join(fixture(done), 'backlog'), 'ABC-1'));
  assert.strictEqual(s.actual, '03');
  assert.strictEqual(s.accionSiguiente, null);
  const plain = ticketState(normalize(workflow), 'ABC-1', readTicket(path.join(fixture({ 'ABC-1/resolver/00-intake.json': contracts['ABC-1/resolver/00-intake.json'] }), 'backlog'), 'ABC-1'));
  assert.strictEqual(plain.accionSiguiente, null);
});

test('status prints the loop block and marks the steps', () => {
  const root = fixture({ ...contracts, 'ABC-1/resolver/loop-build.json': loopFile });
  const r = spawnSync(process.execPath, [CLI, 'status', 'ABC-1', '--backlog', path.join(root, 'backlog'), '--workflow', path.join(root, 'wf'), '--data', path.join(root, 'data')], {
    encoding: 'utf8',
    env: { ...process.env, REARGENTICS_HOME: path.join(root, 'none') },
  });
  assert.strictEqual(r.status, 0, r.stderr);
  const out = r.stdout.split(/\r?\n/);
  assert.match(out[0], /next is 02 \(step loop --ticket ABC-1\)/);
  assert.ok(out.some((l) => /^02 .*↻build$/.test(l)), r.stdout);
  assert.ok(out.some((l) => /^03 .*↻build$/.test(l)), r.stdout);
  assert.ok(!out.some((l) => /^01 .*↻/.test(l)));
  const i = out.indexOf('loop build · iteration 2/3 · phase review');
  assert.ok(i > 0, r.stdout);
  assert.strictEqual(out[i + 1], '  checks: unit pass, lint fail');
  assert.strictEqual(out[i + 3], '    F3 The handler swallows the error and returns 200 for a failed save, hidi');
  assert.ok(out.includes('  escalation: max iterations'));
});
