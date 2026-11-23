#!/usr/bin/env node
// Session side: what the agent runs to talk to the browser and to read a ticket.
//   resolver-view [open] [ABC-123]          starts the server if it is not running (it stays in the background) and opens the browser
//   resolver-view stop                      stops the server
//   resolver-view url                       URL of the UI (with token)
//   resolver-view ticket [ABC-123]          URL of a ticket's panel
//   resolver-view say "text" [--choices "Yes|No"] [--reply-to 12]
//   resolver-view say -                     text from stdin (long markdown)
//   resolver-view focus <step> [part]       marks which step and part is being worked on
//   resolver-view focus --clear
//   resolver-view wait                      blocks until a message arrives from the browser and prints it
//   resolver-view status ABC-123 [--json]   ticket state (contracts + journal), no server needed
//   resolver-view preflight ABC-123 [--step NN]   binaries, credentials and MCP the run (or that step) will need; exit 1 if a blocking one is missing
// Where things are read from: `$REARGENTICS_HOME/config.json` (default `~/.reargentics/config.json`).
// Options for status, preflight and open: --profile <id>, --backlog <dir>, --workflow <dir>, --data <dir>.
const fs = require('fs');
const path = require('path');
const { spawn } = require('child_process');
const { readTicket, ticketState } = require('./ticket');
const { loopLines } = require('./loops');
const { readJournal, proyectarJournal, duracion, miles } = require('./journal');
const { loadWorkflow } = require('./workflow');
const { resolveContext, stateDir } = require('./config');
const { preflight, loadPreflight, loadTicketFile, format, stepsToCheck } = require('./preflight');

const dir = stateDir();
const out = (msg) => process.stdout.write(`${msg}\n`);
const fail = (msg) => {
  process.stderr.write(`${msg}\n`);
  process.exit(1);
};

function session() {
  try {
    return JSON.parse(fs.readFileSync(path.join(dir, 'session.json'), 'utf8'));
  } catch {
    return fail('resolver-view is not running: start it with `resolver-view open`.');
  }
}

async function api(method, route, body) {
  const s = session();
  const res = await fetch(`http://127.0.0.1:${s.port}${route}`, {
    method,
    headers: { 'Content-Type': 'application/json', 'x-resolver-token': s.token },
    body: body ? JSON.stringify(body) : undefined,
  });
  const data = await res.json();
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data;
}

function flag(args, name) {
  const i = args.indexOf(`--${name}`);
  if (i === -1) return undefined;
  const [, value] = args.splice(i, 2);
  return value;
}

const readStdin = () =>
  new Promise((resolve) => {
    let data = '';
    process.stdin.setEncoding('utf8');
    process.stdin.on('data', (c) => (data += c));
    process.stdin.on('end', () => resolve(data));
  });

function printMessages(messages, byId) {
  for (const m of messages) {
    const parent = m.replyTo && byId.get(m.replyTo);
    const context = parent ? `, replies to #${parent.id}: "${parent.text.split('\n')[0].slice(0, 80)}"` : '';
    out(`[resolver-view] message from the browser #${m.id}${context}:`);
    out(m.text);
  }
}

// Paths come from the config and the optional flags; the running server is not needed.
function contextFrom(args, key) {
  const opts = Object.fromEntries(['profile', 'backlog', 'workflow', 'data'].map((n) => [n, flag(args, n)]));
  try {
    return resolveContext({ key, ...opts });
  } catch (e) {
    return fail(e.message);
  }
}

const STEP_STATUS = { completo: 'done', esperando: 'waiting for OK', atencion: 'done, alerts', bloqueado: 'blocked', siguiente: 'next', pendiente: 'pending', 'no-aplica': 'not applicable' };

function printStatus(e, j) {
  const current = e.pasos.find((p) => p.id === e.actual);
  out(`${e.ticket} · ${e.tipo || 'no triage'} · ${e.recorrido.nombre} · ${e.progreso.hechos}/${e.progreso.total} steps · ${current ? `next is ${current.id}${e.accionSiguiente ? ` (${e.accionSiguiente})` : ''}` : 'path finished'}`);
  if (j && !j.vacio) {
    const t = j.tokens;
    out(`run ${j.abierta ? 'open' : 'closed'} · ${j.sesiones.length} ${j.sesiones.length === 1 ? 'session' : 'sessions'} · ${duracion(j.duracionMs)} total, ${duracion(j.trabajoMs)} in steps, ${duracion(j.esperaMs)} waiting for the user`);
    out(`${j.agentes.length} agent${j.agentes.length === 1 ? '' : 's'}${j.agentesEnCurso ? ` (${j.agentesEnCurso} running)` : ''} · tokens: ${miles(t.input + t.cache_write)} in · ${miles(t.cache_read)} cache · ${miles(t.output)} out`);
  } else {
    out('no journal: the run was not opened with `journal start`');
  }
  out('');
  const looped = e.pasos.some((x) => x.bucle);
  out(`step  status         attempts  in steps  agents  errors${looped ? '  loop' : ''}`);
  for (const p of e.pasos.filter((x) => x.aplica || e.contratos[x.id])) {
    const r = j?.pasos?.[p.id];
    const status = r?.enCurso ? 'running' : STEP_STATUS[p.estado] || p.estado;
    out(`${p.id.padEnd(6)}${status.padEnd(14)} ${String(r?.intentos ?? '—').padEnd(9)} ${duracion(r?.trabajoMs).padEnd(9)} ${String(r?.agentes ?? '—').padEnd(7)} ${r?.errores ?? '—'}${looped && p.bucle ? `  ↻${p.bucle}` : ''}`);
  }
  for (const l of e.bucles) {
    out('');
    for (const line of loopLines(l)) out(line);
  }
  const block = (title, rows) => {
    if (!rows.length) return;
    out('');
    out(`${title}:`);
    for (const f of rows) out(`  ${f}`);
  };
  if (j && !j.vacio) {
    block('Waiting for the user', j.gatesAbiertos.map((g) => `${g.paso ?? '—'} ${g.tipo} for ${duracion(g.esperaMs)}${g.pregunta ? `: ${g.pregunta}` : ''}`));
    block('By model', Object.entries(j.porModelo).map(([m, x]) => `${m}: ${x.agentes} agent${x.agentes === 1 ? '' : 's'}, ${miles(x.tokens.output)} out`));
    block('Repeated errors', j.erroresRepetidos.map((x) => `${x.paso ?? '—'} ${x.tool} ×${x.ocurrencias}${x.checkpoint ? '' : ' (no checkpoint)'}: ${x.error}`));
    block('Journal alerts', j.alertas);
  }
  block('Pending actions', e.acciones.filter((a) => a.estado === 'pending-ok' || a.estado === 'pending-user').map((a) => `${a.paso} ${a.nombre}${a.entidad ? ` · ${a.entidad}` : ''} (${a.estado})`));
}

async function alive(s) {
  try {
    return (await fetch(`http://127.0.0.1:${s.port}/api/health`, { signal: AbortSignal.timeout(1000) })).ok;
  } catch {
    return false;
  }
}

function readSession() {
  try {
    return JSON.parse(fs.readFileSync(path.join(dir, 'session.json'), 'utf8'));
  } catch {
    return null;
  }
}

// Detached from this terminal: closing it does not stop the server.
async function start(serverArgs) {
  const previous = readSession();
  if (previous && (await alive(previous))) return previous;
  fs.mkdirSync(dir, { recursive: true });
  const log = fs.openSync(path.join(dir, 'server.log'), 'a');
  spawn(process.execPath, [path.join(__dirname, 'server.js'), ...serverArgs], { detached: true, stdio: ['ignore', log, log], windowsHide: true, env: process.env }).unref();
  for (let i = 0; i < 50; i++) {
    await new Promise((r) => setTimeout(r, 200));
    const s = readSession();
    if (s && s.pid !== previous?.pid && (await alive(s))) return s;
  }
  return fail(`resolver-view did not start: see ${path.join(dir, 'server.log')}`);
}

function openBrowser(url) {
  const [cmd, args] =
    process.platform === 'win32' ? ['rundll32', ['url.dll,FileProtocolHandler', url]] : process.platform === 'darwin' ? ['open', [url]] : ['xdg-open', [url]];
  spawn(cmd, args, { detached: true, stdio: 'ignore' }).unref();
}

const commands = {
  async open(args) {
    const serverArgs = [];
    for (const n of ['profile', 'backlog', 'workflow', 'data']) {
      const v = flag(args, n);
      if (v) serverArgs.push(`--${n}`, v);
    }
    const key = args[0]?.toUpperCase();
    if (key) serverArgs.push('--ticket', key);
    const s = await start(serverArgs);
    const url = `http://localhost:${s.port}/ticket.html?t=${s.token}${key ? `&k=${encodeURIComponent(key)}` : ''}`;
    openBrowser(url);
    out(url);
  },

  async stop() {
    const s = readSession();
    if (!s || !(await alive(s))) return out('resolver-view is not running');
    process.kill(s.pid);
    out(`resolver-view stopped (pid ${s.pid})`);
  },

  async status(args) {
    const json = args.includes('--json');
    const rest = args.filter((a) => a !== '--json');
    const key = (rest.find((a, i) => !a.startsWith('--') && !(i && rest[i - 1].startsWith('--'))) || '').toUpperCase();
    if (!key) return fail('Usage: resolver-view status ABC-123 [--json]');
    const ctx = contextFrom(rest, key);
    let state;
    let j;
    try {
      const raw = readJournal(ctx.backlog, key, { data: ctx.data, profile: ctx.profile });
      j = raw && proyectarJournal(raw);
      state = ticketState(loadWorkflow(ctx.workflow), key, readTicket(ctx.backlog, key), j);
    } catch (e) {
      return fail(e.message);
    }
    if (json) return out(JSON.stringify({ ...state, journal: j }, null, 2));
    printStatus(state, j);
  },

  async preflight(args) {
    const key = (args.find((a, i) => !a.startsWith('--') && !(i && args[i - 1].startsWith('--'))) || '').toUpperCase();
    if (!key) return fail('Usage: resolver-view preflight ABC-123 [--step NN]');
    const only = flag(args, 'step');
    const ctx = contextFrom(args, key);
    let file;
    let pre;
    try {
      file = loadTicketFile(ctx.backlog, key, { readTicket });
      pre = loadPreflight(ctx.workflow);
    } catch (e) {
      return fail(`preflight failed: ${e.message}`);
    }
    const state = file.nuevo ? null : ticketState(loadWorkflow(ctx.workflow), key, file.ticket);
    const r = preflight({ spec: pre.spec, steps: stepsToCheck(state, only), intake: file.intake, nuevo: file.nuevo });
    out(format(r, { missing: pre.missing }));
    if (!r.ok) process.exitCode = 1;
  },

  async url() {
    out(session().url);
  },

  async ticket(args) {
    const s = session();
    out(`http://localhost:${s.port}/ticket.html?t=${s.token}${args[0] ? `&k=${encodeURIComponent(args[0])}` : ''}`);
  },

  async say(args) {
    const choices = flag(args, 'choices');
    const replyTo = flag(args, 'reply-to');
    const text = args[0] === '-' ? await readStdin() : args.join(' ');
    const m = await api('POST', '/api/agent/say', { text, choices: choices ? choices.split('|') : undefined, replyTo });
    out(`sent #${m.id}`);
  },

  async focus(args) {
    const f = args[0] === '--clear' ? null : { paso: args[0], parte: args[1] };
    if (f && !f.paso) return fail('Usage: resolver-view focus <step> [part] | resolver-view focus --clear');
    await api('POST', '/api/agent/focus', f || {});
    out(f ? `focus: ${f.paso}${f.parte ? ` · ${f.parte}` : ''}` : 'focus cleared');
  },

  // Looping long-poll: survives server restarts and only ends when there are messages.
  // When it ends, the agent harness wakes the session with the output.
  async wait() {
    for (;;) {
      try {
        const { messages } = await api('GET', '/api/agent/wait?timeout=25000');
        if (messages.length) {
          const state = await api('GET', '/api/state');
          printMessages(messages, new Map(state.messages.map((m) => [m.id, m])));
          return;
        }
      } catch {
        await new Promise((r) => setTimeout(r, 3000));
      }
    }
  },
};

async function main() {
  let [cmd, ...args] = process.argv.slice(2);
  if (!cmd || /^[A-Z][A-Z0-9]+-\d+$/i.test(cmd)) [cmd, args] = ['open', cmd ? [cmd] : []];
  const run = commands[cmd];
  if (!run) return fail('Commands: open · stop · status · preflight · url · ticket · say · focus · wait');
  try {
    await run(args);
  } catch (e) {
    fail(e.message);
  }
}

main();
