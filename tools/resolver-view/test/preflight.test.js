const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { preflight, format, envKeys, pendingSteps, stepsToCheck, valuesAt, loadPreflight, loadTicketFile } = require('../src/preflight');

const ROOT = path.join('X:', 'product');
const J = (...p) => path.join(ROOT, ...p);

// A package's preflight.json with neutral checks (schemas/resolver/preflight.schema.json).
const spec = {
  binaries: [
    { name: 'git', blocking: true, hint: 'install git' },
    { name: 'docker', blocking: false, blockingFor: ['09'], hint: 'install Docker' },
    { name: 'python', blocking: false, reject: 'WindowsApps', versionArg: '--version', hint: 'install real Python' },
    { name: 'poppler', blocking: false, hint: 'install poppler' },
  ],
  commands: [
    { id: 'docker daemon', run: ['docker', 'info'], requires: 'docker', blocking: false, blockingFor: ['09'], hint: 'start Docker Desktop' },
    { id: 'git token', run: ['git', 'credential', 'fill'], stdin: 'protocol=https\nhost=example.com\n\n', expect: '^password=.+', blocking: true, hint: 'log in with git' },
  ],
  files: [{ path: J('tokenfile'), nonEmpty: true, blocking: true, hint: 'create the token file' }],
  env: [
    { name: 'API_EMAIL', file: J('.env'), blocking: false, blockingFor: ['13'], hint: 'set it' },
    { name: 'API_PASSWORD', file: J('.env'), blocking: false, blockingFor: ['13'], hint: 'set it' },
  ],
  mcp: [{ name: 'deploy-gate', path: J('tools', 'deploy-gate', 'dist', 'server.js'), steps: ['13'], blocking: true, hint: 'build it' }],
  repos: [{ from: 'artifact.repos[].local', managers: { 'pnpm-lock.yaml': 'pnpm', 'yarn.lock': 'yarn' }, blocking: true, hint: 'clone it or fix the path' }],
};

const intakeWith = (...repos) => ({ artefacto: { repos } });

// Fake system: binaries on PATH, existing files and command results.
function sys({ bins = {}, files = {}, runs = {} } = {}) {
  return {
    which: (b) => bins[b] || [],
    run: (cmd, args) => runs[`${path.basename(cmd)} ${args[0]}`] || { ok: false, out: '' },
    read: (f) => (f in files ? files[f] : null),
    exists: (f) => f in files,
  };
}

const all = () =>
  sys({
    bins: { git: ['git'], docker: ['docker'], python: ['C:\\Python312\\python.exe'], poppler: ['poppler'], pnpm: ['pnpm'] },
    files: {
      [path.join(ROOT, 'tokenfile')]: 'tok',
      [path.join(ROOT, '.env')]: 'API_EMAIL=a@b\nAPI_PASSWORD="x"\n',
      [path.join(ROOT, 'tools', 'deploy-gate', 'dist', 'server.js')]: '',
      [path.join('X:', 'repo')]: '',
      [path.join('X:', 'repo', 'pnpm-lock.yaml')]: '',
    },
    runs: { 'docker info': { ok: true }, 'python.exe --version': { ok: true, out: 'Python 3.12.1' }, 'git credential': { ok: true, out: 'protocol=https\nhost=example.com\nusername=u\npassword=secret' } },
  });

test('with everything present it passes and shows no credential value', () => {
  const r = preflight({ spec, steps: ['09', '13'], intake: intakeWith({ nombre: 'repo', local: path.join('X:', 'repo') }), sys: all() });
  assert.ok(r.ok, format(r));
  const text = format(r);
  assert.doesNotMatch(text, /secret|a@b/);
  assert.match(text, /pnpm \(repo\)\s+ok/);
  assert.match(text, /MCP deploy-gate \(step 13\)\s+ok/);
});

test('a binary matching `reject` does not count and only warns', () => {
  const s = all();
  s.which = ((w) => (b) => (b === 'python' ? ['C:\\Users\\u\\AppData\\Local\\Microsoft\\WindowsApps\\python.exe'] : w(b)))(s.which);
  const r = preflight({ spec, sys: s });
  const py = r.filas.find((f) => f.que === 'python');
  assert.strictEqual(py.ok, false);
  assert.strictEqual(py.bloquea, false);
  assert.strictEqual(py.hacer, 'install real Python');
  assert.ok(r.ok);
});

test('a stopped daemon blocks only when pending steps use it (blockingFor)', () => {
  const s = all();
  s.run = ((r) => (cmd, args) => (cmd === 'docker' ? { ok: false } : r(cmd, args)))(s.run);
  assert.ok(preflight({ spec, steps: ['12'], sys: s }).ok);
  const r = preflight({ spec, steps: ['09'], sys: s });
  assert.strictEqual(r.ok, false);
  assert.match(format(r), /docker daemon\s+missing/);
});

test('missing env vars block their steps and are named without values', () => {
  const s = all();
  s.read = ((l) => (f) => (f.endsWith('.env') ? 'API_EMAIL=a@b\nAPI_PASSWORD=\n' : l(f)))(s.read);
  const r = preflight({ spec, steps: ['13'], sys: s });
  assert.strictEqual(r.ok, false);
  const pw = r.filas.find((f) => f.que === 'API_PASSWORD');
  assert.strictEqual(pw.hacer, 'set it');
  assert.doesNotMatch(format(r), /a@b/);
  assert.ok(preflight({ spec, steps: ['12'], sys: s }).ok);
});

test('an env var set in the process environment counts', () => {
  const s = all();
  s.read = () => '';
  process.env.RV_TEST_VAR = 'x';
  try {
    const r = preflight({ spec: { env: [{ name: 'RV_TEST_VAR', file: path.join(ROOT, '.env'), blocking: true, hint: 'x' }] }, sys: s });
    assert.ok(r.ok);
  } finally {
    delete process.env.RV_TEST_VAR;
  }
});

test('a missing local repo blocks and so does an MCP that is not built', () => {
  const s = all();
  s.exists = ((e) => (f) => !f.endsWith('server.js') && e(f))(s.exists);
  const r = preflight({ spec, steps: ['13'], intake: intakeWith({ nombre: 'other', local: path.join('X:', 'nothing') }), sys: s });
  assert.strictEqual(r.ok, false);
  assert.deepStrictEqual(r.filas.filter((f) => !f.ok).map((f) => f.que), ['MCP deploy-gate (step 13)', 'repo other']);
});

test('a command whose output does not match is reported', () => {
  const s = all();
  s.run = ((r) => (cmd, args) => (cmd === 'git' && args[0] === 'credential' ? { ok: true, out: 'username=u' } : r(cmd, args)))(s.run);
  const r = preflight({ spec, sys: s });
  assert.strictEqual(r.ok, false);
  assert.strictEqual(r.filas.find((f) => f.que === 'git token').hacer, 'log in with git');
});

test('envKeys ignores comments and empty values', () => {
  assert.deepStrictEqual([...envKeys('# X=1\nA=1\nexport B="2"\nC=\nD=""\n')], ['A', 'B']);
});

test('pendingSteps takes the steps still to run', () => {
  const state = { pasos: [{ id: '00', estado: 'completo' }, { id: '03', estado: 'atencion' }, { id: '07', estado: 'no-aplica' }, { id: '09', estado: 'esperando' }] };
  assert.deepStrictEqual(pendingSteps(state), ['09']);
  assert.deepStrictEqual(pendingSteps(null), []);
});

test('--step narrows the check to that step: a credential only step 13 needs does not block step 00', () => {
  const state = { pasos: [{ id: '00', estado: 'siguiente' }, { id: '13', estado: 'pendiente' }] };
  assert.deepStrictEqual(stepsToCheck(state, undefined), ['00', '13']);
  assert.deepStrictEqual(stepsToCheck(state, '00'), ['00']);
  assert.deepStrictEqual(stepsToCheck(null, '13'), ['13']);
  const noEnv = sys({ bins: { git: ['git'] }, files: { [J('tokenfile')]: 'x' }, runs: { 'git credential': { ok: true, out: 'password=x' } } });
  assert.strictEqual(preflight({ spec: { env: spec.env }, steps: stepsToCheck(state, '00'), sys: noEnv }).ok, true);
  assert.strictEqual(preflight({ spec: { env: spec.env }, steps: stepsToCheck(state, '13'), sys: noEnv }).ok, false);
});

test('repos: reads artifact.repos[].local, expands ~ and detects the package manager from the lockfile', () => {
  assert.deepStrictEqual(valuesAt({ artefacto: { repos: [{ local: '~/x' }, { nombre: 'n' }] } }, 'artifact.repos[]').length, 2);
  const s = all();
  s.exists = ((e) => (f) => f.includes('yarnrepo') || e(f))(s.exists);
  s.which = ((w) => (b) => (b === 'yarn' ? [] : w(b)))(s.which);
  const r = preflight({ spec, intake: intakeWith({ name: 'y', local: path.join('X:', 'yarnrepo') }), sys: { ...s, exists: (f) => (f.endsWith('yarn.lock') ? true : s.exists(f)) } });
  assert.strictEqual(r.ok, false);
  assert.deepStrictEqual(r.filas.filter((f) => !f.ok).map((f) => f.que), ['yarn (y)']);
});

test('a command whose required binary is absent is skipped', () => {
  const s = all();
  s.which = ((w) => (b) => (b === 'docker' ? [] : w(b)))(s.which);
  const r = preflight({ spec, steps: ['09'], sys: s });
  assert.ok(!r.filas.some((f) => f.que === 'docker daemon'));
  assert.strictEqual(r.ok, false);
});

test('a package without preflight.json has nothing to verify; an invalid one fails', () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'rv-pf-'));
  const none = loadPreflight(dir);
  assert.strictEqual(none.missing, true);
  const r = preflight({ spec: none.spec, sys: all() });
  assert.match(format(r, { missing: true }), /no preflight\.json/);
  fs.writeFileSync(path.join(dir, 'preflight.json'), '{ bad');
  assert.throws(() => loadPreflight(dir), /preflight\.json/);
});

test('a ticket without a folder fails with a clear message', () => {
  assert.throws(() => loadTicketFile('X:/b', 'ABC-99999999', { readTicket: () => { throw new Error('missing'); } }), /ABC-99999999 has no ticket folder/);
});

test('a ticket folder without an intake contract is a new ticket and does not claim a full ok', () => {
  const f = loadTicketFile('X:/b', 'ABC-1', { readTicket: () => ({ contratos: [], historial: [] }) });
  assert.strictEqual(f.nuevo, true);
  const r = preflight({ spec, nuevo: f.nuevo, sys: all() });
  assert.ok(r.ok);
  const text = format(r);
  assert.doesNotMatch(text, /^preflight ok$/m);
  assert.match(text, /when the intake closes/);
});

test('a ticket with an intake contract returns it', () => {
  const c = { paso: '00-intake' };
  const f = loadTicketFile('X:/b', 'ABC-1', { readTicket: () => ({ contratos: [{ archivo: '00-intake.json', contrato: c }] }) });
  assert.strictEqual(f.nuevo, false);
  assert.strictEqual(f.intake, c);
});
