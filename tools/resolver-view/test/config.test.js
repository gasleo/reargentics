const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { loadConfig, resolveProfile, resolveContext, stateDir, globToRegExp } = require('../src/config');

function home(config) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'rv-home-'));
  if (config) fs.writeFileSync(path.join(dir, 'config.json'), JSON.stringify(config));
  return { dir, env: { REARGENTICS_HOME: dir } };
}

const vault = path.join(os.tmpdir(), 'rv-vault');
const config = {
  schema: 1,
  vault: { root: vault },
  data: path.join(os.tmpdir(), 'rv-data'),
  profiles: {
    personal: { main: 'personal', repos: ['~/projects/**'] },
    acme: { main: 'acme-main', ticketPattern: 'ABC-\\d+', repos: [path.join(os.tmpdir(), 'acme-code', '**')], resolver: { workflow: '{{vault.config}}/resolver' } },
    other: { main: 'other', ticketPattern: 'ZZZ-\\d+', vault: { root: path.join(os.tmpdir(), 'other-vault') }, resolver: { workflow: path.join(os.tmpdir(), 'other-wf') } },
  },
  active: ['personal', 'acme', 'other'],
};

test('reads config.json from $REARGENTICS_HOME and fails clearly without it', () => {
  const { env } = home(config);
  assert.strictEqual(loadConfig(env).schema, 1);
  assert.throws(() => loadConfig(home().env), /No configuration found/);
  const bad = home();
  fs.writeFileSync(path.join(bad.dir, 'config.json'), '{ nope');
  assert.throws(() => loadConfig(bad.env), /not valid JSON/);
});

test('the profile comes from --profile, then from the ticket pattern, then from the cwd', () => {
  assert.strictEqual(resolveProfile(config, { key: 'ABC-12', profile: 'other' }), 'other');
  assert.strictEqual(resolveProfile(config, { key: 'ABC-12', cwd: '/nowhere' }), 'acme');
  assert.strictEqual(resolveProfile(config, { key: 'ZZZ-1', cwd: path.join(os.tmpdir(), 'acme-code', 'repo') }), 'other');
  assert.strictEqual(resolveProfile(config, { key: 'QQQ-1', cwd: path.join(os.tmpdir(), 'acme-code', 'repo', 'src') }), 'acme');
  assert.throws(() => resolveProfile(config, { key: 'QQQ-1', cwd: '/nowhere' }), /No profile matches/);
  assert.throws(() => resolveProfile(config, { profile: 'ghost' }), /Unknown profile/);
});

test('inactive profiles are not matched by ticket or cwd', () => {
  assert.throws(() => resolveProfile({ ...config, active: ['personal'] }, { key: 'ABC-1', cwd: '/nowhere' }), /No profile matches/);
});

test('repos globs match the folder and everything below it, not a sibling with the same prefix', () => {
  const re = globToRegExp('/work/acme/**');
  assert.ok(re.test('/work/acme'));
  assert.ok(re.test('/work/acme/api/src'));
  assert.ok(!re.test('/work/acme-other'));
  assert.ok(globToRegExp('/work/*/api').test('/work/x/api'));
  assert.ok(!globToRegExp('/work/*/api').test('/work/x/y/api'));
});

test('resolveContext derives backlog and workflow from the profile and the vault', () => {
  const { env } = home(config);
  const ctx = resolveContext({ key: 'ABC-1', env });
  assert.strictEqual(ctx.profile, 'acme');
  assert.strictEqual(ctx.backlog, path.join(vault, 'acme-main', 'backlog'));
  assert.strictEqual(ctx.workflow, path.resolve(path.join(vault, 'acme-main', 'config', 'resolver')));
  assert.strictEqual(ctx.data, config.data);
});

test('a profile may use its own vault root and an absolute workflow path', () => {
  const { env } = home(config);
  const ctx = resolveContext({ key: 'ZZZ-1', env });
  assert.strictEqual(ctx.backlog, path.join(os.tmpdir(), 'other-vault', 'other', 'backlog'));
  assert.strictEqual(ctx.workflow, path.resolve(path.join(os.tmpdir(), 'other-wf')));
});

test('the data directory defaults to <home>/data and flags override the config', () => {
  const { dir, env } = home({ ...config, data: undefined });
  assert.strictEqual(resolveContext({ key: 'ABC-1', env }).data, path.join(dir, 'data'));
  const ctx = resolveContext({ key: 'ABC-1', env, backlog: '/b', workflow: '/w', data: '/d' });
  assert.deepStrictEqual([ctx.backlog, ctx.workflow.endsWith('w'), ctx.data], ['/b', true, '/d']);
});

test('a profile without resolver.workflow asks for --workflow; without config, backlog and workflow flags are enough', () => {
  const { env } = home(config);
  assert.throws(() => resolveContext({ profile: 'personal', env }), /no resolver\.workflow/);
  const empty = home().env;
  assert.throws(() => resolveContext({ key: 'ABC-1', env: empty }), /No configuration found/);
  const ctx = resolveContext({ key: 'ABC-1', env: empty, backlog: '/b', workflow: '/w' });
  assert.strictEqual(ctx.backlog, '/b');
});

test('the server state lives under <home>/state/resolver-view unless overridden', () => {
  const { dir, env } = home();
  assert.strictEqual(stateDir(env), path.join(dir, 'state', 'resolver-view'));
  assert.strictEqual(stateDir({ ...env, RESOLVER_VIEW_DIR: '/x' }), '/x');
});
