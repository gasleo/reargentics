// State of a ticket inside the resolver workflow, computed from the JSON contracts each step leaves
// in <backlog>/<ticket>/resolver/. Read only: it never writes to the backlog.
const fs = require('fs');
const path = require('path');
const { readLoops, projectLoop, FILE: LOOP_FILE } = require('./loops');

const KEY = /^[A-Z][A-Z0-9]+-\d+$/;
const GLOBAL_THRESHOLD = 0.5;
const GLOBAL_THRESHOLD_BY_STEP = { '05': 0.4 };

// Contracts are English now; tickets written before the rename use Spanish keys and values. Both are
// accepted and normalized to the keys used below (the projected keys stay as the web panel reads them).
const CONTRACT_KEYS = { step: 'paso', answers: 'respuestas', entities: 'entidades', deviations: 'desvios', low_confidence: 'baja_confianza', global_confidence: 'confianza_global', evidence: 'evidencia', actions: 'acciones', added_steps: 'pasos_agregados', artifact: 'artefacto' };
const ANSWER_KEYS = { value: 'valor', confidence: 'confianza', origin: 'origen', resolved: 'resuelto', derived_from: 'derivada_de' };
const ENTITY_KEYS = { id: 'id', answers: 'respuestas', confidence: 'confianza', actions: 'acciones', artifact: 'artefacto' };
const KNOWN_CONTRACT = ['ticket', ...Object.keys(CONTRACT_KEYS), ...Object.values(CONTRACT_KEYS)];
const KNOWN_ANSWER = [...Object.keys(ANSWER_KEYS), ...Object.values(ANSWER_KEYS)];
const KNOWN_ENTITY = Object.keys(ENTITY_KEYS).concat(['respuestas', 'confianza', 'acciones', 'artefacto']);
const ACTION_VALUES = { 'pendiente-ok': 'pending-ok', 'pendiente-usuario': 'pending-user', hecho: 'done', descartado: 'discarded' };
const ORIGIN_VALUES = { deterministica: 'deterministic', usuario: 'user', clasificada: 'classified', derivada: 'derived' };

const renameKeys = (obj, map) => Object.fromEntries(Object.entries(obj || {}).map(([k, v]) => [map[k] || k, v]));
const normalizeActions = (actions) => Object.fromEntries(Object.entries(actions || {}).map(([k, v]) => [k, ACTION_VALUES[v] || v]));

function normalizeAnswers(answers) {
  return Object.fromEntries(
    Object.entries(answers || {}).map(([id, a]) => {
      const r = renameKeys(a, ANSWER_KEYS);
      if (ORIGIN_VALUES[r.origen]) r.origen = ORIGIN_VALUES[r.origen];
      if (r.resuelto === 'conservador') r.resuelto = 'conservative';
      return [id, r];
    }),
  );
}

function normalizeContract(c) {
  const n = renameKeys(c, CONTRACT_KEYS);
  if (n.respuestas) n.respuestas = normalizeAnswers(n.respuestas);
  if (n.acciones) n.acciones = normalizeActions(n.acciones);
  if (n.artefacto && typeof n.artefacto === 'object') {
    const a = n.artefacto;
    n.artefacto = { ...a, ...(a.steps && !a.pasos ? { pasos: a.steps } : {}), ...(a.result !== undefined && a.resultado === undefined ? { resultado: a.result } : {}) };
  }
  if (Array.isArray(n.entidades)) {
    n.entidades = n.entidades.map((e) => {
      const m = renameKeys(e, ENTITY_KEYS);
      return { ...m, respuestas: m.respuestas && normalizeAnswers(m.respuestas), acciones: m.acciones && normalizeActions(m.acciones) };
    });
  }
  return n;
}

// loop-<id>.json is the build loop's state, not a step contract.
const jsonFiles = (dir) => fs.readdirSync(dir).filter((f) => f.endsWith('.json') && !LOOP_FILE.test(f)).sort();
const norm = (v) => String(v ?? '').normalize('NFD').replace(/[̀-ͯ]/g, '').toUpperCase();
const isYes = (v) => ['SI', 'YES'].includes(norm(v));
const isUser = (r) => r.origen === 'user' || r.confirmado_por === 'usuario' || r.confirmado_por === 'user' || r.confirmed_by === 'user';

// The ticket folder is `resolver/`. Before the rename it was `flujo/`: it is still read when
// `resolver/` does not exist, for one release.
function ticketDir(backlog, key) {
  const current = path.join(backlog, key, 'resolver');
  if (fs.existsSync(current)) return current;
  const legacy = path.join(backlog, key, 'flujo');
  return fs.existsSync(legacy) ? legacy : null;
}

function listTickets(backlog) {
  let dirs;
  try {
    dirs = fs.readdirSync(backlog, { withFileTypes: true });
  } catch {
    return [];
  }
  return dirs
    .filter((d) => d.isDirectory() && KEY.test(d.name) && ticketDir(backlog, d.name))
    .map((d) => {
      const dir = ticketDir(backlog, d.name);
      const files = jsonFiles(dir);
      const mtime = Math.max(0, ...files.map((f) => fs.statSync(path.join(dir, f)).mtimeMs));
      return { key: d.name, contratos: files.length, modificado: mtime ? new Date(mtime).toISOString() : null };
    })
    .sort((a, b) => (b.modificado || '').localeCompare(a.modificado || ''));
}

function readTicket(backlog, key) {
  if (!KEY.test(key || '')) throw new Error(`Invalid ticket: ${key}`);
  const dir = ticketDir(backlog, key);
  if (!dir) throw new Error(`${key} has no contracts: ${key}/resolver/ is missing in the backlog.`);
  const read = (d, archivo) => {
    const file = path.join(d, archivo);
    const modificado = fs.statSync(file).mtime.toISOString();
    try {
      const raw = JSON.parse(fs.readFileSync(file, 'utf8'));
      return { archivo, modificado, contrato: { ...normalizeContract(raw), __keys: Object.keys(raw) } };
    } catch (e) {
      return { archivo, modificado, error: e.message };
    }
  };
  const historyDir = fs.existsSync(path.join(dir, 'history')) ? path.join(dir, 'history') : path.join(dir, 'historial');
  return {
    dir,
    contratos: jsonFiles(dir).map((f) => read(dir, f)),
    loops: readLoops(dir),
    historial: fs.existsSync(historyDir) ? jsonFiles(historyDir).map((f) => read(historyDir, f)) : [],
  };
}

// Step ids are two digits with an optional letter (11b): cutting at two characters confused it with 11.
const stepPrefix = (text) => (/^\d\d[a-z]?/.exec(text) || [text.slice(0, 2)])[0];
const stepId = (record) => stepPrefix(record.contrato?.paso || record.archivo);

// Picks the path of the workflow for a ticket. A new-format workflow lets the intake contract name the
// path (`artifact.path`) or list its steps (`artifact.steps`); the first path is the default. The legacy
// model routed with two intake questions (T2 = yes: short fix; T1 = BUG or HOTFIX: bug path).
function choosePath(model, intake) {
  const byId = (id) => model.recorridos.find((r) => r.id === id);
  const answers = intake?.respuestas || {};
  if (model.legacy) {
    if (isYes(answers.T2?.valor) && byId('fix-chico')) return byId('fix-chico');
    if (['BUG', 'HOTFIX'].includes(norm(answers.T1?.valor)) && byId('bug')) return byId('bug');
    return byId('feature') || model.recorridos[0];
  }
  const named = byId(intake?.artefacto?.path);
  if (named) return named;
  const listed = intake?.artefacto?.pasos || [];
  if (listed.length) {
    const score = (r) => listed.filter((s) => r.pasos.map((p) => p.replace('?', '')).includes(s)).length;
    return [...model.recorridos].sort((a, b) => score(b) - score(a))[0];
  }
  return model.recorridos[0];
}

// The routing questions of the first step declare in `decide` which step they activate ("YES activates 04").
function activators(model) {
  const map = {};
  const first = model.pasos[0]?.id;
  for (const q of model.preguntas.filter((p) => p.paso === first)) {
    for (const [, step] of (q.decide || '').matchAll(/(?:activa|activates) (\d\d[a-z]?)/g)) (map[step] ||= []).push(q.id);
  }
  return map;
}

function enrichAnswers(answers = {}, questions, warnings, where) {
  return Object.entries(answers).map(([id, r]) => {
    const q = questions.get(id);
    if (!q && questions.size) warnings.push({ donde: where, texto: `${id} is not in the workflow model` });
    const extra = Object.keys(r).filter((k) => !KNOWN_ANSWER.includes(k));
    if (extra.length) warnings.push({ donde: where, texto: `${id}: ${extra.join(', ')} is not in the contract schema` });
    if (q?.valores && r.valor !== undefined && !q.valores.map(norm).includes(norm(r.valor))) {
      warnings.push({ donde: where, texto: `${id} = ${r.valor} is not one of the declared values (${q.valores.join(' · ')})` });
    }
    const user = isUser(r);
    const belowThreshold = typeof r.confianza === 'number' && q?.umbral !== undefined && r.confianza < q.umbral;
    return {
      id,
      ...r,
      pregunta: q ? { texto: q.texto, tipo: q.tipo, umbral: q.umbral, esperado: q.esperado, conservador: q.conservador, decide: q.decide, valores: q.valores } : null,
      cumple: q?.tipo === 'verificacion' && q.esperado ? norm(r.valor) === norm(q.esperado) : null,
      bajoUmbral: belowThreshold,
      usuario: user,
    };
  });
}

// The contract is written once with `pending-ok`; the coordinator journals what happened next
// (`action.ok/done/discard`), so the latest journal event of the same step and name wins.
const listActions = (actions = {}, extra, journal = []) =>
  Object.entries(actions).map(([nombre, estado]) => {
    const later = journal.find((j) => j.nombre === nombre && j.paso === extra.paso) || journal.find((j) => j.nombre === nombre && !j.paso);
    return later && later.estado !== 'pending-ok' ? { nombre, ...extra, estado: later.estado, desde: later.desde } : { nombre, estado, ...extra };
  });

function enrichContract(record, key, questions, warnings, journalActions) {
  const { __keys, ...c } = record.contrato;
  const id = stepId(record);
  const where = record.archivo;
  const unknown = (__keys || Object.keys(c)).filter((k) => !KNOWN_CONTRACT.includes(k));
  if (unknown.length) warnings.push({ donde: where, texto: `Fields outside the schema: ${unknown.join(', ')}` });
  if (c.ticket && c.ticket !== key) warnings.push({ donde: where, texto: `The contract says ticket ${c.ticket}` });
  if (!c.paso) warnings.push({ donde: where, texto: 'Missing required field `step`' });

  const entities = (c.entidades || []).map((e) => {
    const others = Object.keys(e).filter((k) => !KNOWN_ENTITY.includes(k));
    if (others.length) warnings.push({ donde: `${where} · ${e.id}`, texto: `Fields outside the schema: ${others.join(', ')}` });
    return {
      id: e.id,
      confianza: e.confianza,
      respuestas: enrichAnswers(e.respuestas, questions, warnings, `${where} · ${e.id}`),
      acciones: listActions(e.acciones, { paso: id, entidad: e.id }, journalActions),
      artefacto: e.artefacto,
    };
  });
  const threshold = GLOBAL_THRESHOLD_BY_STEP[id] ?? GLOBAL_THRESHOLD;
  const answers = enrichAnswers(c.respuestas, questions, warnings, where);
  const actions = [...listActions(c.acciones, { paso: id }, journalActions), ...entities.flatMap((e) => e.acciones)];

  const alerts = [];
  for (const d of c.desvios || []) alerts.push(`Deviation in ${d}`);
  const evaluated = [...answers.map((r) => ['', r]), ...entities.flatMap((e) => e.respuestas.map((r) => [`${e.id}: `, r]))];
  for (const [prefix, r] of evaluated) {
    if (r.cumple === false && !(c.desvios || []).includes(r.id)) alerts.push(`${prefix}${r.id} = ${r.valor}, expected ${r.pregunta.esperado}`);
    if (r.bajoUmbral && !r.resuelto && !r.usuario) alerts.push(`${prefix}${r.id} below its threshold, unresolved`);
  }
  if (!entities.length && typeof c.confianza_global === 'number' && c.confianza_global < threshold) alerts.push(`Global confidence ${c.confianza_global} < ${threshold}`);
  for (const e of entities) if (typeof e.confianza === 'number' && e.confianza < threshold) alerts.push(`${e.id}: confidence ${e.confianza} < ${threshold}`);

  const result = c.artefacto?.resultado || '';
  let estado = 'completo';
  if (/^(blocked|bloqueado)/.test(result)) estado = 'bloqueado';
  // pending-user does not reopen the step: it depends on a third party or on a later step. A result of
  // waiting-ok stops waiting once every action it waited on was approved, done or discarded.
  else if (actions.some((a) => a.estado === 'pending-ok')) estado = 'esperando';
  else if (/^(waiting|esperando)/.test(result) && !(/^(waiting|esperando)-ok/.test(result) && actions.length)) estado = 'esperando';
  else if (alerts.length) estado = 'atencion';

  return {
    paso: id,
    nombre: c.paso,
    archivo: record.archivo,
    modificado: record.modificado,
    estado,
    resultado: result || null,
    alertas: alerts,
    respuestas: answers,
    entidades: entities,
    confianza_global: c.confianza_global,
    umbral: threshold,
    desvios: c.desvios || [],
    baja_confianza: c.baja_confianza || [],
    evidencia: c.evidencia,
    acciones: actions,
    pasos_agregados: c.pasos_agregados || [],
    artefacto: c.artefacto || {},
  };
}

// `journal`: the projection of the run's journal, when there is one (its actions update the contracts').
function ticketState(model, key, { contratos, historial, loops: loopFiles = [] }, journal) {
  const questions = new Map(model.preguntas.map((q) => [q.id, q]));
  const defs = new Map(model.pasos.map((p) => [p.id, p]));
  const warnings = [];
  const first = model.pasos[0]?.id || '00';

  const byStep = new Map();
  for (const r of contratos) {
    if (r.error) {
      warnings.push({ donde: r.archivo, texto: `Invalid JSON: ${r.error}` });
      continue;
    }
    const id = stepId(r);
    const prev = byStep.get(id);
    if (prev) warnings.push({ donde: r.archivo, texto: `Two contracts for step ${id}; the most recent is used` });
    if (!prev || prev.modificado < r.modificado) byStep.set(id, r);
  }
  const contractsByStep = {};
  for (const [id, r] of byStep) contractsByStep[id] = enrichContract(r, key, questions, warnings, journal?.acciones || []);

  const intake = byStep.get(first)?.contrato;
  const intakeAnswers = intake?.respuestas || {};
  const route = choosePath(model, intake);
  const order = route.pasos.map((p) => p.replace('?', ''));

  const addedBy = {};
  for (const c of Object.values(contractsByStep)) for (const p of c.pasos_agregados) addedBy[p] ||= c.paso;
  const listed = intake?.artefacto?.pasos;
  const active = new Set([first, ...(listed || (model.legacy ? [] : order)), ...Object.keys(addedBy)]);
  const ids = [...new Set([...order, ...[...active].filter((p) => !order.includes(p)).sort()])];
  const act = activators(model);

  const reason = (id, applies) => {
    if (addedBy[id]) return `Added by ${addedBy[id]}`;
    const qs = act[id] || [];
    const answered = qs.filter((q) => intakeAnswers[q]);
    if (answered.length) {
      return answered
        .map((q) => {
          const r = intakeAnswers[q];
          const marks = [r.resuelto === 'conservative' && 'conservative', isUser(r) && 'confirmed by the user', r.derivada_de && `derived from ${r.derivada_de}`].filter(Boolean);
          return `${q} = ${r.valor}${marks.length ? ` (${marks.join(', ')})` : ''}`;
        })
        .join(' · ');
    }
    if (model.legacy && !applies && id === '01') return `T1 = ${intakeAnswers.T1?.valor ?? '—'}: only BUG and HOTFIX`;
    if (model.legacy && !applies && isYes(intakeAnswers.T2?.valor)) return 'T2 = YES: small fix';
    return defs.get(id)?.aplica || '';
  };

  const steps = ids.map((id) => {
    const contract = contractsByStep[id];
    const applies = intake ? active.has(id) : true;
    return {
      id,
      nombre: defs.get(id)?.nombre || id,
      opcional: route.pasos.includes(`${id}?`),
      aplica: applies,
      motivo: reason(id, applies),
      estado: contract ? contract.estado : applies ? 'pendiente' : 'no-aplica',
      tieneContrato: Boolean(contract),
      pesado: (model.heavy || []).includes(id),
      bucle: (model.loops || []).find((l) => l.implement === id || (l.review || []).includes(id))?.id ?? null,
    };
  });
  // A step with alerts is done: the alerts are shown, but they do not stop the routing.
  const done = (p) => p.estado === 'completo' || p.estado === 'atencion';
  const current = steps.find((p) => p.aplica && !done(p));
  if (current && current.estado === 'pendiente') current.estado = 'siguiente';
  const loops = loopFiles.map(projectLoop);
  // A step of a loop that was not accepted is run by the loop, not step by step.
  const accionSiguiente = current?.bucle && loops.find((l) => l.id === current.bucle)?.fase !== 'accepted' ? `step loop --ticket ${key}` : null;
  const applicable = steps.filter((p) => p.aplica);

  const versions = {};
  for (const h of historial) (versions[h.contrato ? stepId(h) : stepPrefix(h.archivo)] ||= []).push({ archivo: h.archivo, modificado: h.modificado, error: h.error });

  return {
    ticket: key,
    tipo: intakeAnswers.T1?.valor ?? null,
    recorrido: { id: route.id, nombre: route.nombre },
    actual: current?.id ?? null,
    accionSiguiente,
    bucles: loops,
    progreso: { hechos: applicable.filter(done).length, total: applicable.length },
    pasos: steps,
    contratos: contractsByStep,
    acciones: Object.values(contractsByStep).flatMap((c) => c.acciones),
    avisos: warnings,
    historial: versions,
  };
}

module.exports = { listTickets, readTicket, ticketState, ticketDir, KEY };
