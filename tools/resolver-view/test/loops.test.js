const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { spawnSync } = require('child_process');

const SCRIPT = path.join(__dirname, '..', '..', '..', 'scripts', 'validate-workflow.mjs');
const EXAMPLE = path.join(__dirname, '..', '..', '..', 'examples', 'resolver-workflow');

const step = (id, slug) => ({ id, slug, name: slug, model: 'fast', effort: 'low', budget: { context: 90000, calls: 20 } });

// Writes a package whose workflow has the given loops and validates it.
function validate(loops) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'loops-'));
  try {
    for (const f of ['ports.json', 'preflight.json', 'contract.md', 'orchestration.md', 'brief.md']) {
      fs.copyFileSync(path.join(EXAMPLE, f), path.join(dir, f));
    }
    const steps = [step('01', 'plan'), step('02', 'code'), step('03', 'review'), step('04', 'audit')];
    fs.mkdirSync(path.join(dir, 'steps'));
    for (const s of steps) fs.writeFileSync(path.join(dir, 'steps', `${s.id}-${s.slug}.md`), '# note\n');
    fs.writeFileSync(path.join(dir, 'workflow.json'), JSON.stringify({ title: 't', steps, loops }));
    const r = spawnSync(process.execPath, [SCRIPT, dir], { encoding: 'utf8' });
    return { code: r.status, out: r.stdout + r.stderr };
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
}

test('a valid loop passes', () => {
  const r = validate([{ id: 'build', implement: '02', review: ['03', '04'], max_iterations: 3 }]);
  assert.strictEqual(r.code, 0, r.out);
});

test('review and implement must exist', () => {
  const r = validate([{ id: 'build', implement: '09', review: ['03', '08'] }]);
  assert.strictEqual(r.code, 1);
  assert.match(r.out, /implement names unknown step 09/);
  assert.match(r.out, /review names unknown step 08/);
});

test('implement cannot be in review', () => {
  const r = validate([{ id: 'build', implement: '02', review: ['02'] }]);
  assert.strictEqual(r.code, 1);
  assert.match(r.out, /implement 02 is also in review/);
});

test('a review step must come after implement', () => {
  const r = validate([{ id: 'build', implement: '03', review: ['02'] }]);
  assert.strictEqual(r.code, 1);
  assert.match(r.out, /review step 02 comes before implement 03/);
});

test('max_iterations is 1 to 10', () => {
  assert.strictEqual(validate([{ id: 'build', implement: '02', review: ['03'], max_iterations: 11 }]).code, 1);
  assert.strictEqual(validate([{ id: 'build', implement: '02', review: ['03'], max_iterations: 0 }]).code, 1);
});
