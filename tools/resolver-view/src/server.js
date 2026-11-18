#!/usr/bin/env node
// Local server of the viewer: serves the UI, pushes state over SSE and acts as a mailbox between the
// browser and the agent session. No dependencies: Node's http.
const http = require('http');
const { execFile } = require('child_process');
const fs = require('fs');
const os = require('os');
const path = require('path');
const crypto = require('crypto');
const { Hub } = require('./hub');
const { listTickets, readTicket, ticketState } = require('./ticket');
const { readJournal, proyectarJournal } = require('./journal');
const { codexSessions, sumarCodex } = require('./codex');
const { loadWorkflow, workflowFile } = require('./workflow');
const { resolveContext, stateDir } = require('./config');

const WEB = path.join(__dirname, '..', 'web');
const MIME = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.css': 'text/css; charset=utf-8', '.svg': 'image/svg+xml' };
const MAX_WAIT_MS = 30000;
const REPO_ROOT = path.resolve(__dirname, '..', '..', '..');
const WORKER_KEY = /^[A-Za-z0-9_-]+$/;
const WORKER_STEP = /^[0-9]{2}[a-z]?$/;
const WORKER_INT = /^[0-9]+$/;

// `context` = { profile, backlog, workflow, data } as resolved by config.resolveContext.
// `stepBin` = [cmd, ...prefixArgs] of step.exe; tests pass a fake.
function createServer({ dir, context, codexRoot = path.join(os.homedir(), '.codex', 'sessions'), stepBin = [path.join(REPO_ROOT, 'bin', 'step.exe')], token = crypto.randomBytes(16).toString('hex') } = {}) {
  const { backlog, workflow, data, profile } = context;
  const hub = new Hub({ dir });
  const model = watchModel(workflow, (m) => hub.emit('model', m));

  const authorized = (req, url) => {
    const given = req.headers['x-resolver-token'] || url.searchParams.get('t') || '';
    return given.length === token.length && crypto.timingSafeEqual(Buffer.from(given), Buffer.from(token));
  };

  const routes = [
    ['GET', '/api/health', () => ({ ok: true, pid: process.pid })],
    ['GET', '/api/tickets', () => ({ backlog, tickets: listTickets(backlog) })],
    ['GET', '/api/ticket', (req, url) => {
      const { model: m, error } = model.current();
      if (!m) throw new Error(error || 'No workflow loaded.');
      const key = url.searchParams.get('k');
      const raw = readJournal(backlog, key, { data, profile });
      const journal = sumarCodex(raw && proyectarJournal(raw), codexSessions(key, codexRoot));
      return { ...ticketState(m, key, readTicket(backlog, key), journal), journal };
    }],
    ['GET', '/api/worker', (req, url) => worker(url, stepBin, profile)],
    ['GET', '/api/state', () => ({ ...hub.snapshot(), model: model.current() })],
    ['POST', '/api/messages', async (req) => {
      const { text, replyTo } = await readBody(req);
      return hub.add({ from: 'user', text, replyTo });
    }],
    ['POST', '/api/agent/say', async (req) => {
      const { text, choices, replyTo } = await readBody(req);
      return hub.add({ from: 'agent', text, choices, replyTo });
    }],
    ['POST', '/api/agent/focus', async (req) => hub.setFocus(await readBody(req))],
    ['GET', '/api/agent/wait', async (req, url) => {
      const timeout = Math.min(Number(url.searchParams.get('timeout')) || MAX_WAIT_MS, MAX_WAIT_MS);
      return { messages: await hub.waitForAgent(timeout) };
    }],
  ];

  const server = http.createServer(async (req, res) => {
    const url = new URL(req.url, 'http://localhost');

    if (url.pathname.startsWith('/api/')) {
      if (url.pathname !== '/api/health' && !authorized(req, url)) return send(res, 401, { error: 'Invalid token.' });
      if (url.pathname === '/api/events' && req.method === 'GET') return events(req, res, hub, model);
      const route = routes.find(([method, p]) => method === req.method && p === url.pathname);
      if (!route) return send(res, 404, { error: 'Not found' });
      try {
        return send(res, 200, await route[2](req, url));
      } catch (e) {
        return send(res, e.status || 400, { error: e.message });
      }
    }

    const file = path.join(WEB, url.pathname === '/' ? 'index.html' : path.normalize(url.pathname));
    if (file.startsWith(WEB) && fs.existsSync(file) && fs.statSync(file).isFile()) {
      res.writeHead(200, { 'Content-Type': MIME[path.extname(file)] || 'application/octet-stream' });
      return fs.createReadStream(file).pipe(res);
    }
    send(res, 404, { error: 'Not found' });
  });

  server.on('close', () => model.close());
  return { server, hub, token };
}

// What the step worker did, read by step.exe from its transcript. Exit 1 = the ticket has no runs yet.
function worker(url, stepBin, profile) {
  const q = (name) => url.searchParams.get(name);
  const bad = (msg, status = 400) => Object.assign(new Error(msg), { status });
  const key = q('k');
  if (!key || !WORKER_KEY.test(key)) throw bad('Invalid ticket key.');
  const args = ['log', '--ticket', key, '--profile', profile];
  if (q('step') !== null) {
    if (!WORKER_STEP.test(q('step'))) throw bad('Invalid step.');
    args.push('--step', q('step'));
  }
  for (const name of ['attempt', 'since']) {
    if (q(name) === null) continue;
    if (!WORKER_INT.test(q(name))) throw bad(`Invalid ${name}.`);
    args.push(`--${name}`, q(name));
  }
  args.push('--json');
  const [cmd, ...prefix] = [].concat(stepBin);
  return new Promise((resolve, reject) => {
    execFile(cmd, [...prefix, ...args], { timeout: 15000, maxBuffer: 20 * 1024 * 1024, windowsHide: true }, (err, stdout, stderr) => {
      if (err) {
        if (err.code === 1 && /no .*runs?/i.test(stderr)) return resolve({ none: true });
        return reject(bad(stderr.trim() || err.message, 502));
      }
      try {
        resolve(JSON.parse(stdout));
      } catch {
        reject(bad('step.exe returned invalid JSON.', 502));
      }
    });
  });
}

function events(req, res, hub, model) {
  res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache', Connection: 'keep-alive' });
  const write = (type, data) => res.write(`event: ${type}\ndata: ${JSON.stringify(data)}\n\n`);
  write('snapshot', { ...hub.snapshot(), model: model.current() });
  const unsubscribe = hub.subscribe(write);
  const keepAlive = setInterval(() => res.write(': ping\n\n'), 20000);
  req.on('close', () => {
    clearInterval(keepAlive);
    unsubscribe();
  });
}

// The workflow lives in files that are edited by hand or from the session: it is reread when it changes
// and, if it becomes invalid, the last good version is kept and the error is reported.
function watchModel(workflowDir, onChange) {
  const file = () => workflowFile(workflowDir);
  let current = { model: null, error: null, file: file() };
  const load = () => {
    try {
      current = { model: loadWorkflow(workflowDir), error: null, file: file() };
    } catch (e) {
      current = { model: current.model, error: e.message, file: file() };
    }
    onChange(current);
  };
  load();
  let timer;
  let watcher = null;
  try {
    watcher = fs.watch(workflowDir, (event, name) => {
      if (!['workflow.json', 'modelo.json'].includes(name)) return;
      clearTimeout(timer);
      timer = setTimeout(load, 150);
    });
  } catch {
    current.error = `Cannot watch ${workflowDir}`;
  }
  return { current: () => current, close: () => watcher && watcher.close() };
}

const send = (res, status, body) => {
  res.writeHead(status, { 'Content-Type': 'application/json; charset=utf-8' });
  res.end(JSON.stringify(body));
};

const readBody = (req) =>
  new Promise((resolve, reject) => {
    let data = '';
    req.on('data', (c) => (data += c));
    req.on('end', () => {
      try {
        resolve(data ? JSON.parse(data) : {});
      } catch {
        reject(new Error('The body is not valid JSON.'));
      }
    });
  });

async function main() {
  const arg = (name) => {
    const i = process.argv.indexOf(`--${name}`);
    return i > -1 ? process.argv[i + 1] : undefined;
  };
  const dir = arg('dir') || stateDir();
  fs.mkdirSync(dir, { recursive: true });
  const sessionFile = path.join(dir, 'session.json');

  // A single instance: if one is already alive, report its URL and do not start another.
  const existing = readSession(sessionFile);
  if (existing && (await alive(existing.port))) {
    process.stdout.write(`resolver-view is already running: ${existing.url}\n`);
    return;
  }

  const context = resolveContext({ key: arg('ticket'), profile: arg('profile'), backlog: arg('backlog'), workflow: arg('workflow'), data: arg('data') });
  const { server, token } = createServer({ dir, context });
  const listen = (port) => server.listen(port, '127.0.0.1');
  server.on('error', (e) => {
    if (e.code === 'EADDRINUSE') return listen(0);
    throw e;
  });
  server.on('listening', () => {
    const { port } = server.address();
    const url = `http://localhost:${port}/?t=${token}`;
    fs.writeFileSync(sessionFile, JSON.stringify({ port, token, pid: process.pid, url, ...context }, null, 2));
    process.stdout.write(`resolver-view at ${url}\n  tickets: http://localhost:${port}/ticket.html?t=${token}\n  profile: ${context.profile}\n  workflow: ${context.workflow}\n  backlog: ${context.backlog}\n`);
  });
  listen(Number(arg('port') || process.env.RESOLVER_VIEW_PORT || 4391));
}

function readSession(file) {
  try {
    return JSON.parse(fs.readFileSync(file, 'utf8'));
  } catch {
    return null;
  }
}

async function alive(port) {
  try {
    const res = await fetch(`http://127.0.0.1:${port}/api/health`, { signal: AbortSignal.timeout(1000) });
    return res.ok;
  } catch {
    return false;
  }
}

if (require.main === module) main();

module.exports = { createServer };
