// Preflight of a run: what the environment must have before the steps that need it. The checks are not
// in this code: they come from the workflow package's `preflight.json` (schema
// schemas/resolver/preflight.schema.json): binaries, env vars, MCP servers, files, commands and the
// repos listed by the intake contract, each blocking or not. A check with `steps` runs only while one
// of those steps is pending; `blockingFor` makes it blocking only in that case. It never prints or
// stores the value of a credential: it only says whether it is there.
const fs = require('fs');
const path = require('path');
const { spawnSync } = require('child_process');
const { expand } = require('./config');

function system() {
  const run = (cmd, args, opts = {}) => {
    const r = spawnSync(cmd, args, { encoding: 'utf8', timeout: 15000, windowsHide: true, ...opts });
    return { ok: r.status === 0, out: `${r.stdout || ''}${r.stderr || ''}`.trim() };
  };
  return {
    which(bin) {
      const r = run(process.platform === 'win32' ? 'where.exe' : 'which', [bin]);
      return r.ok ? r.out.split(/\r?\n/).filter(Boolean) : [];
    },
    run,
    read: (file) => {
      try {
        return fs.readFileSync(file, 'utf8');
      } catch {
        return null;
      }
    },
    exists: (file) => fs.existsSync(file),
  };
}

// Keys with a non-empty value in a .env; the values do not leave this function.
function envKeys(text) {
  const keys = new Set();
  for (const line of (text || '').split(/\r?\n/)) {
    const m = /^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*)$/.exec(line);
    if (m && m[2].replace(/^["']|["']$/g, '').trim()) keys.add(m[1]);
  }
  return keys;
}

// Steps still to run, from the ticket state.
const pendingSteps = (state) => (state ? state.pasos.filter((p) => p.aplica !== false && !['no-aplica', 'completo', 'atencion'].includes(p.estado)).map((p) => p.id) : []);
// `only` (--step NN) narrows the check to that one step: a credential only step 13 needs must not block step 00.
const stepsToCheck = (state, only) => (only ? [only] : pendingSteps(state));

// Values at a path like `artifact.repos[].local` of the intake contract (internal keys are the
// legacy ones, so the English first segments are aliased).
const ALIAS = { artifact: 'artefacto', answers: 'respuestas', entities: 'entidades' };
function valuesAt(obj, from) {
  let nodes = [obj];
  for (const seg of from.split('.')) {
    const many = seg.endsWith('[]');
    const key = seg.replace('[]', '');
    nodes = nodes.flatMap((n) => {
      const v = n?.[key] ?? n?.[ALIAS[key]];
      return many ? (Array.isArray(v) ? v : []) : v === undefined ? [] : [v];
    });
  }
  return nodes;
}

// The package's preflight.json; a package without one has nothing to verify.
function loadPreflight(workflowDir) {
  const file = path.join(workflowDir, 'preflight.json');
  let text;
  try {
    text = fs.readFileSync(file, 'utf8');
  } catch {
    return { spec: {}, missing: true };
  }
  try {
    return { spec: JSON.parse(text), missing: false };
  } catch (e) {
    throw new Error(`preflight.json: ${e.message}`);
  }
}

// The ticket's folder is its `resolver/` in the backlog. Without it there is nothing to verify: error.
// With the folder but no intake contract it is a new ticket: no repos or steps yet.
function loadTicketFile(backlog, key, { readTicket }) {
  let ticket;
  try {
    ticket = readTicket(backlog, key);
  } catch (e) {
    throw new Error(`${key} has no ticket folder: ${e.message} Check the key or the configured backlog.`);
  }
  const first = ticket.contratos.find((c) => c.contrato && /^00/.test(c.archivo)) || ticket.contratos.find((c) => c.contrato);
  return { ticket, intake: first?.contrato, nuevo: !first };
}

function preflight({ spec = {}, nuevo = false, steps = [], intake = null, sys = system() } = {}) {
  const rows = [];
  const fix = (p) => path.normalize(expand(String(p || '')));
  const pending = (item) => item.steps.some((x) => steps.includes(x));
  // Items with `steps` are skipped while none is pending.
  const active = (item) => !Array.isArray(item.steps) || pending(item);
  const blocking = (item) => (Array.isArray(item.blockingFor) ? item.blocking || item.blockingFor.some((x) => steps.includes(x)) : item.blocking);
  const row = (item, what, ok, detail = '') => rows.push({ que: what, ok, hacer: ok ? '' : item.hint, bloquea: Boolean(blocking(item)), detalle: detail });

  const found = new Map();
  for (const b of (spec.binaries || []).filter(active)) {
    const all = sys.which(b.name);
    const real = b.reject ? all.find((p) => !new RegExp(b.reject, 'i').test(p)) : all[0];
    const ran = real && b.versionArg ? sys.run(real, [b.versionArg]) : { ok: Boolean(real), out: '' };
    found.set(b.name, Boolean(real && ran.ok));
    row(b, b.name, Boolean(real && ran.ok), real && ran.ok ? ran.out : '');
  }

  for (const c of (spec.commands || []).filter(active)) {
    if (c.requires && found.get(c.requires) === false) continue;
    const [cmd, ...args] = c.run;
    const r = sys.run(cmd, args, { input: c.stdin, env: { ...process.env, GIT_TERMINAL_PROMPT: '0', GCM_INTERACTIVE: 'never' } });
    row(c, c.id, r.ok && (!c.expect || new RegExp(c.expect, 'm').test(r.out)));
  }

  for (const f of (spec.files || []).filter(active)) {
    const file = fix(f.path);
    row(f, f.path, f.nonEmpty ? Boolean(sys.read(file)?.trim()) : sys.exists(file));
  }

  const dotenvs = new Map();
  for (const e of (spec.env || []).filter(active)) {
    const file = e.file && fix(e.file);
    if (file && !dotenvs.has(file)) dotenvs.set(file, sys.read(file));
    row(e, e.name, Boolean(process.env[e.name]?.trim()) || Boolean(file && envKeys(dotenvs.get(file)).has(e.name)));
  }

  for (const m of (spec.mcp || []).filter(active)) row(m, `MCP ${m.name}${m.steps ? ` (step ${m.steps.join(', ')})` : ''}`, sys.exists(fix(m.path)));

  for (const r of (spec.repos || []).filter(active)) {
    for (const repo of intake ? valuesAt(intake, r.from.replace(/\.[^.]+$/, '')) : []) {
      const name = repo.nombre || repo.name || repo.id || '?';
      const local = repo[r.from.split('.').pop()];
      if (!local) continue;
      const dir = fix(local);
      if (!sys.exists(dir)) {
        row(r, `repo ${name}`, false);
        continue;
      }
      for (const [lock, manager] of Object.entries(r.managers || {})) {
        if (sys.exists(path.join(dir, lock))) row(r, `${manager} (${name})`, sys.which(manager).length > 0);
      }
    }
  }

  return { filas: rows, nuevo, ok: rows.every((f) => f.ok || !f.bloquea) };
}

function format({ filas, ok, nuevo }, { missing = false } = {}) {
  const lines = [];
  if (filas.length) {
    const width = Math.max(...filas.map((f) => f.que.length)) + 2;
    lines.push(`${'check'.padEnd(width)}status   what to do`);
    for (const f of filas) {
      const status = f.ok ? 'ok' : f.bloquea ? 'missing' : 'warning';
      lines.push(`${f.que.padEnd(width)}${status.padEnd(9)}${f.ok ? f.detalle : f.hacer}`);
    }
    lines.push('');
  }
  if (missing) lines.push('the workflow package has no preflight.json: nothing to verify beyond the repos');
  lines.push(
    ok && nuevo
      ? 'general preflight ok; the ticket has no intake contract yet: repos and steps are verified when the intake closes (run preflight again)'
      : ok
        ? 'preflight ok'
        : 'preflight failed: there are blocking gaps; record `block` in the journal and stop',
  );
  return lines.join('\n');
}

module.exports = { preflight, loadPreflight, loadTicketFile, format, envKeys, pendingSteps, stepsToCheck, valuesAt };
