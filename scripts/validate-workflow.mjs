// Validates a resolver workflow package against schemas/resolver/ and checks that every step has its note.
// No dependencies: the validator implements the subset of JSON Schema the schemas use
// (type, enum, required, properties, additionalProperties, items, minItems, minLength, minimum, maximum, pattern, $ref to #/$defs).
// Usage: node scripts/validate-workflow.mjs <package-dir> [contract.json ...]
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const schemaDir = path.join(root, 'schemas', 'resolver');

// A fresh worker starts at about 66k tokens (prompt, tools, hooks): a smaller budget stops it before it works.
const MIN_CONTEXT = 90000;

const typeOf = (v) => (Array.isArray(v) ? 'array' : v === null ? 'null' : Number.isInteger(v) ? 'integer' : typeof v);
const isType = (v, t) => (t === 'number' ? typeof v === 'number' : typeOf(v) === t);

function validate(value, schema, rootSchema, at, errors) {
  if (schema.$ref) {
    const name = schema.$ref.replace('#/$defs/', '');
    return validate(value, rootSchema.$defs[name], rootSchema, at, errors);
  }
  if (schema.type) {
    const types = Array.isArray(schema.type) ? schema.type : [schema.type];
    if (!types.some((t) => isType(value, t))) {
      errors.push(`${at}: expected ${types.join(' or ')}, got ${typeOf(value)}`);
      return;
    }
  }
  if (schema.enum && !schema.enum.includes(value)) errors.push(`${at}: ${JSON.stringify(value)} is not one of ${schema.enum.join(', ')}`);
  if (typeof value === 'string') {
    if (schema.minLength !== undefined && value.length < schema.minLength) errors.push(`${at}: shorter than ${schema.minLength}`);
    if (schema.pattern && !new RegExp(schema.pattern).test(value)) errors.push(`${at}: ${JSON.stringify(value)} does not match ${schema.pattern}`);
  }
  if (typeof value === 'number') {
    if (schema.minimum !== undefined && value < schema.minimum) errors.push(`${at}: below ${schema.minimum}`);
    if (schema.maximum !== undefined && value > schema.maximum) errors.push(`${at}: above ${schema.maximum}`);
  }
  if (Array.isArray(value)) {
    if (schema.minItems !== undefined && value.length < schema.minItems) errors.push(`${at}: fewer than ${schema.minItems} items`);
    if (schema.items) value.forEach((item, i) => validate(item, schema.items, rootSchema, `${at}[${i}]`, errors));
  }
  if (typeOf(value) === 'object') {
    for (const key of schema.required || []) if (!(key in value)) errors.push(`${at}: missing "${key}"`);
    const props = schema.properties || {};
    for (const [key, v] of Object.entries(value)) {
      const where = at === '$' ? `$.${key}` : `${at}.${key}`;
      if (props[key]) validate(v, props[key], rootSchema, where, errors);
      else if (schema.additionalProperties === false) errors.push(`${where}: not allowed`);
      else if (typeof schema.additionalProperties === 'object') validate(v, schema.additionalProperties, rootSchema, where, errors);
    }
  }
}

function readJson(file, problems) {
  try {
    return JSON.parse(fs.readFileSync(file, 'utf8'));
  } catch (e) {
    problems.push(`${file}: ${e.code === 'ENOENT' ? 'missing' : 'invalid JSON (' + e.message + ')'}`);
    return null;
  }
}

function check(file, schemaName, problems, optional = false) {
  if (optional && !fs.existsSync(file)) return null;
  const data = readJson(file, problems);
  if (data === null) return null;
  const schema = JSON.parse(fs.readFileSync(path.join(schemaDir, `${schemaName}.schema.json`), 'utf8'));
  const errors = [];
  validate(data, schema, schema, '$', errors);
  for (const e of errors) problems.push(`${path.basename(file)} ${e}`);
  return data;
}

const [dir, ...contracts] = process.argv.slice(2);
if (!dir) {
  console.error('usage: node scripts/validate-workflow.mjs <package-dir> [contract.json ...]');
  process.exit(2);
}
const problems = [];
const workflow = check(path.join(dir, 'workflow.json'), 'workflow', problems);
check(path.join(dir, 'ports.json'), 'ports', problems);
check(path.join(dir, 'preflight.json'), 'preflight', problems);
for (const f of ['contract.md', 'orchestration.md', 'brief.md']) {
  if (!fs.existsSync(path.join(dir, f))) problems.push(`${f}: missing`);
}
for (const c of contracts) check(c, 'contract', problems);

if (workflow) {
  const ids = workflow.steps.map((s) => s.id);
  const seen = new Set();
  for (const id of ids) {
    if (seen.has(id)) problems.push(`workflow.json: duplicate step id ${id}`);
    seen.add(id);
  }
  for (const s of workflow.steps) {
    const ctx = s.budget && s.budget.context;
    if (typeof ctx === 'number' && ctx < MIN_CONTEXT) problems.push(`workflow.json: step ${s.id} budget.context ${ctx} is below ${MIN_CONTEXT}: a fresh worker already starts at about 66k tokens`);
    const note = path.join(dir, 'steps', `${s.id}-${s.slug}.md`);
    if (!fs.existsSync(note)) problems.push(`steps/${s.id}-${s.slug}.md: missing note for step ${s.id}`);
  }
  const unknown = (list, where) => list.filter((id) => !seen.has(id)).forEach((id) => problems.push(`workflow.json: ${where} names unknown step ${id}`));
  unknown(workflow.heavy || [], 'heavy');
  unknown((workflow.paths || []).flat(), 'paths');
  const order = new Map(ids.map((id, i) => [id, i]));
  const loopIds = new Set();
  for (const l of workflow.loops || []) {
    const where = `workflow.json: loop ${l.id}`;
    if (loopIds.has(l.id)) problems.push(`${where}: duplicate loop id`);
    loopIds.add(l.id);
    if (!seen.has(l.implement)) problems.push(`${where}: implement names unknown step ${l.implement}`);
    for (const r of Object.keys(l.review_runners || {})) {
      if (!(l.review || []).includes(r)) problems.push(`${where}: review_runners names ${r}, which is not a review step`);
    }
    for (const r of l.review || []) {
      if (!seen.has(r)) problems.push(`${where}: review names unknown step ${r}`);
      else if (r === l.implement) problems.push(`${where}: implement ${r} is also in review`);
      else if (seen.has(l.implement) && order.get(r) < order.get(l.implement)) problems.push(`${where}: review step ${r} comes before implement ${l.implement}`);
    }
  }
  const stepsDir = path.join(dir, 'steps');
  if (fs.existsSync(stepsDir)) {
    const known = new Set(workflow.steps.map((s) => `${s.id}-${s.slug}.md`));
    for (const f of fs.readdirSync(stepsDir)) if (f.endsWith('.md') && !known.has(f)) problems.push(`steps/${f}: note without a step in workflow.json`);
  }
}

if (problems.length) {
  console.error(`INVALID ${dir}`);
  for (const p of problems) console.error(`  ${p}`);
  process.exit(1);
}
console.log(`OK ${dir} (${workflow.steps.length} steps)`);
