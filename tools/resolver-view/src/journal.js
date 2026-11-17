// Journal of a resolver run. Flow events (`run.*`, `step.*`, `gate.*`, `action.*`, `contract.write`,
// `note`) live in <backlog>/<ticket>/resolver/journal.jsonl; diagnostics (`agent.*`, `tool.*`,
// `session.*`) live in <data>/<profile>/diagnostics/<run>.jsonl. Both are written by the `journal`
// binary; here they are only read and projected, merged by run id. Journals written before the split
// (everything in one file, possibly under the legacy `flujo/` folder) still work. Nothing that is
// computed is stored: the journal is the single source.
const fs = require('fs');
const path = require('path');
const { KEY, ticketDir } = require('./ticket');

function parseLines(text, events, invalid) {
  text.split('\n').forEach((line, i) => {
    if (!line.trim()) return;
    try {
      events.push(JSON.parse(line));
    } catch {
      invalid.push(i + 1);
    }
  });
}

const eventKey = (e) => `${e.ts}|${e.type}|${e.session || ''}|${e.agent || ''}|${e.step || ''}`;

// `diagnostics` = { data, profile }: where the diagnostics of each run are read from. Events that
// already appear in the flow journal (legacy single-file journals) are not counted twice.
function readJournal(backlog, key, diagnostics = {}) {
  if (!KEY.test(key || '')) throw new Error(`Invalid ticket: ${key}`);
  const dir = ticketDir(backlog, key);
  let text;
  try {
    text = fs.readFileSync(path.join(dir || path.join(backlog, key, 'resolver'), 'journal.jsonl'), 'utf8');
  } catch {
    return null;
  }
  const eventos = [];
  const invalidas = [];
  parseLines(text, eventos, invalidas);
  if (diagnostics.data && diagnostics.profile) {
    const seen = new Set(eventos.map(eventKey));
    for (const run of [...new Set(eventos.map((e) => e.run).filter((r) => typeof r === 'string' && /^[\w.-]+$/.test(r)))]) {
      let extra;
      try {
        extra = fs.readFileSync(path.join(diagnostics.data, diagnostics.profile, 'diagnostics', `${run}.jsonl`), 'utf8');
      } catch {
        continue;
      }
      const more = [];
      parseLines(extra, more, []);
      for (const e of more) if (!seen.has(eventKey(e))) eventos.push(e);
    }
    eventos.sort((a, b) => String(a.ts).localeCompare(String(b.ts)));
  }
  return { eventos, invalidas };
}

// Event payloads written before the rename use Spanish keys.
const pick = (d, ...names) => {
  for (const n of names) if (d[n] !== undefined) return d[n];
  return undefined;
};

const ms = (a, b) => Math.max(0, Date.parse(b) - Date.parse(a));
const TOKENS = ['input', 'output', 'cache_read', 'cache_write'];
const sumar = (a, b = {}) => Object.fromEntries(TOKENS.map((k) => [k, (a[k] || 0) + (b[k] || 0)]));

// `ahora` cuts what is still open: user waits run until now; the work of an open step only until the
// last event (if the session was closed, it is not counted any further).
function proyectarJournal({ eventos, invalidas }, ahora = new Date().toISOString()) {
  const alertas = invalidas.map((n) => `Journal line ${n} is not JSON`);
  if (!eventos.length) return { vacio: true, alertas };
  const ultimo = eventos[eventos.length - 1].ts;

  const sesiones = new Map();
  const pasos = new Map();
  const agentes = new Map();
  const gates = [];
  const acciones = new Map();
  const errores = new Map();
  const bloqueos = [];
  const checkpoints = [];
  const notas = [];
  const tramos = [];
  const fallas = [];
  let fin = null;
  let pasoActual = null;

  const paso = (id) => {
    if (!pasos.has(id)) pasos.set(id, { id, intentos: 0, tramos: [], resultado: null, agentes: 0, tokens: sumar({}), errores: 0, abierto: null });
    return pasos.get(id);
  };
  const cerrar = (p, ts, resultado, session) => {
    if (session) pasoPorSesion.delete(session);
    p.tramos.push(ms(p.abierto, ts));
    p.abierto = null;
    p.resultado = resultado;
    const t = [...tramos].reverse().find((x) => x.paso === p.id && !x.fin);
    if (t) Object.assign(t, { fin: ts, resultado });
    if (pasoActual === p.id) pasoActual = null;
  };

  const pasoId = (value) => typeof value === 'string' && /^\d{2}[a-z]?$/.test(value.trim()) ? value.trim() : null;
  const pasoPorSesion = new Map();
  for (const original of eventos) {
    const ev = { ...original, step: pasoId(original.step) };
    if (ev.type.startsWith('step.') && !ev.step) {
      if (ev.type === 'step.end') ev.step = pasoPorSesion.get(ev.session) || null;
      if (!ev.step) {
        alertas.push(`Event ${ev.type} without a valid step (${fecha(ev.ts)})`);
        continue;
      }
    }
    if (ev.type === 'step.start' || ev.type === 'step.reopen') pasoPorSesion.set(ev.session, ev.step);
    if (!ev.step && !ev.type.startsWith('step.')) ev.step = pasoPorSesion.get(ev.session) || null;
    const d = ev.data || {};
    const s = sesiones.get(ev.session) || { id: ev.session, inicio: ev.ts, fin: null };
    s.ultimo = ev.ts;
    sesiones.set(ev.session, s);

    switch (ev.type) {
      case 'run.start':
      case 'run.resume':
        fin = null;
        break;
      case 'run.end':
        fin = ev.ts;
        break;
      case 'session.end':
        s.fin = ev.ts;
        break;
      case 'step.start':
      case 'step.reopen': {
        // One step at a time: if another one was left open, the engine missed its step.end.
        for (const q of pasos.values()) {
          if (!q.abierto) continue;
          q.tramos.push(ms(q.abierto, ev.ts));
          q.abierto = null;
          q.resultado = 'interrumpido';
          const t = [...tramos].reverse().find((x) => x.paso === q.id && !x.fin);
          if (t) Object.assign(t, { fin: ev.ts, resultado: 'interrumpido' });
          alertas.push(`${ev.step} started without a step.end for ${q.id} (${fecha(ev.ts)})`);
        }
        const p = paso(ev.step);
        p.intentos++;
        if (ev.type === 'step.reopen') p.reabiertoPor = pick(d, 'by', 'por') || null;
        p.abierto = ev.ts;
        // Only a step launched by `step` (it records the runner) ends when its worker exits.
        p.sesion = d.runner ? ev.session : null;
        p.resultado = null;
        pasoActual = ev.step;
        tramos.push({ paso: ev.step, intento: p.intentos, inicio: ev.ts, fin: null, resultado: null });
        break;
      }
      case 'step.end': {
        const p = paso(ev.step);
        if (p.abierto) p.tramos.push(ms(p.abierto, ev.ts));
        p.abierto = null;
        p.resultado = pick(d, 'result', 'resultado') || 'hecho';
        const t = [...tramos].reverse().find((x) => x.paso === ev.step && !x.fin);
        if (t) Object.assign(t, { fin: ev.ts, resultado: p.resultado });
        if (pasoActual === ev.step) pasoActual = null;
        pasoPorSesion.delete(ev.session);
        break;
      }
      case 'agent.start': {
        const a = agentes.get(ev.agent) || { id: ev.agent, tipo: d.agent_type, paso: ev.step || null, inicio: ev.ts, corridas: 0, fin: null };
        actualizarAgente(a, d, ev);
        a.corridas++;
        a.enCurso = true;
        agentes.set(ev.agent, a);
        break;
      }
      case 'agent.stop': {
        // The transcript is cumulative: the last stop of a resumed agent already carries the total.
        const a = agentes.get(ev.agent) || { id: ev.agent, tipo: d.agent_type, paso: ev.step || null, inicio: null, corridas: 0 };
        actualizarAgente(a, d, ev);
        Object.assign(a, { fin: ev.ts, enCurso: false, modelo: d.model || a.modelo || null, tokens: d.tokens || a.tokens || null, toolCalls: d.tool_calls ?? a.toolCalls ?? null, ultimoMensaje: d.last_message || '' });
        agentes.set(ev.agent, a);
        break;
      }
      case 'tool.error': {
        // The normal output of `git status --short` can reach us from the hook as a failure.
        if (d.tool === 'Bash' && /^(?:\?\?| M|M |A | D|D |R |UU|!!|\s{2}) [^\r\n]+$/.test(d.error || '')) break;
        // A syntax failure in five different subagents is not five retries of the same agent:
        // the checkpoint is required per executor and session.
        const k = `${ev.session || ''}|${ev.agent || 'main'}|${ev.step || ''}|${d.fingerprint}`;
        const e = errores.get(k) || { paso: ev.step || null, fingerprint: d.fingerprint, clave: k, tool: d.tool, error: d.error, ocurrencias: 0, checkpoint: false };
        e.ocurrencias++;
        e.ultima = ev.ts;
        errores.set(k, e);
        if (ev.step) paso(ev.step).errores++;
        fallas.push({ paso: ev.step || null, ts: ev.ts, tool: d.tool, error: d.error, fingerprint: d.fingerprint, clave: k });
        break;
      }
      case 'gate.wait': {
        // The worker and the `step` launcher both journal the same gate (`data.gate`): one wait per gate.
        const id = pick(d, 'gate') ?? null;
        const pregunta = pick(d, 'question', 'pregunta') || '';
        const open = id && gates.find((x) => !x.respondido && x.gate === id && x.paso === (ev.step || null));
        if (open) open.pregunta ||= pregunta;
        else gates.push({ gate: id, tipo: pick(d, 'type', 'tipo') || id || 'other', pregunta, paso: ev.step || null, abierto: ev.ts, respondido: null, respuesta: null });
        // The launcher's wait (same session as its step.start) means the worker exited: the step pauses.
        const p = ev.step && pasos.get(ev.step);
        if (p?.abierto && p.sesion === ev.session) cerrar(p, ev.ts, 'esperando', ev.session);
        break;
      }
      case 'gate.answer': {
        const id = pick(d, 'gate');
        const type = pick(d, 'type', 'tipo') || 'other';
        const g = (id && gates.find((x) => !x.respondido && x.gate === id && (!ev.step || x.paso === ev.step))) ||
          gates.find((x) => !x.respondido && x.tipo === type) || gates.find((x) => !x.respondido);
        if (g) Object.assign(g, { respondido: ev.ts, respuesta: pick(d, 'answer', 'respuesta', 'value') ?? null });
        else alertas.push(`gate.answer without gate.wait (${fecha(ev.ts)})`);
        break;
      }
      case 'action.pending':
      case 'action.ok':
      case 'action.done':
      case 'action.discard': {
        const estado = { 'action.pending': 'pending-ok', 'action.ok': 'ok', 'action.done': 'done', 'action.discard': 'discarded' }[ev.type];
        const nombre = pick(d, 'name', 'nombre', 'action');
        const k = `${ev.step || ''}|${nombre}`;
        acciones.set(k, { nombre, tipo: pick(d, 'type', 'tipo') || acciones.get(k)?.tipo || null, paso: ev.step || null, estado, desde: ev.ts });
        break;
      }
      case 'checkpoint': {
        const moment = pick(d, 'moment', 'momento');
        checkpoints.push({ paso: ev.step || null, momento: moment, veredicto: pick(d, 'verdict', 'veredicto'), ts: ev.ts });
        if (['same-error', 'mismo-error'].includes(moment)) for (const e of errores.values()) if (e.paso === ev.step && e.ocurrencias >= 2) e.checkpoint = true;
        break;
      }
      case 'block':
        bloqueos.push({ paso: ev.step || null, causa: pick(d, 'cause', 'causa'), detalle: pick(d, 'detail', 'detalle'), desde: ev.ts, hasta: null });
        break;
      case 'unblock': {
        const b = [...bloqueos].reverse().find((x) => !x.hasta);
        if (b) b.hasta = ev.ts;
        break;
      }
      case 'note': {
        notas.push({ paso: ev.step || null, texto: pick(d, 'text', 'texto'), ts: ev.ts });
        // `step` journals a failed worker as a note, without step.end.
        const p = d.type === 'step.fail' && ev.step && pasos.get(ev.step);
        if (p?.abierto && p.sesion === ev.session) cerrar(p, ev.ts, 'fail', ev.session);
        break;
      }
    }
  }

  for (const a of agentes.values()) {
    a.duracionMs = a.inicio && a.fin ? ms(a.inicio, a.fin) : null;
    if (a.enCurso && sesiones.get(eventos.find((e) => e.agent === a.id)?.session)?.fin) {
      alertas.push(`Agent ${a.tipo || a.id} was left open when the session ended`);
      a.enCurso = false;
    }
    if (a.paso && pasos.has(a.paso)) {
      const p = pasos.get(a.paso);
      p.agentes++;
      p.tokens = sumar(p.tokens, a.tokens || {});
    }
  }
  for (const p of pasos.values()) {
    if (p.abierto) p.tramos.push(ms(p.abierto, fin || ultimo));
    p.trabajoMs = p.tramos.reduce((n, x) => n + x, 0);
    p.enCurso = Boolean(p.abierto) && !fin;
    delete p.tramos;
    delete p.abierto;
    delete p.sesion;
  }
  for (const g of gates) g.esperaMs = ms(g.abierto, g.respondido || ahora);
  for (const t of tramos) if (!t.fin) Object.assign(t, { fin: fin || ultimo, abierto: !fin });
  const repetidos = [...errores.values()].filter((e) => e.ocurrencias >= 2);
  for (const f of fallas) f.repetido = (errores.get(f.clave)?.ocurrencias || 0) >= 2;
  for (const e of repetidos) if (!e.checkpoint) alertas.push(`Same error ${e.ocurrencias} times in ${e.paso ?? '—'} (${e.tool}) without a checkpoint`);
  for (const b of bloqueos) if (!b.hasta) alertas.push(`Blocked in ${b.paso ?? '—'}: ${b.causa}${b.detalle ? ` · ${b.detalle}` : ''}`);

  const listaAgentes = [...agentes.values()];
  const porModelo = {};
  for (const a of listaAgentes) {
    const m = (porModelo[a.modelo || 'no data'] ||= { agentes: 0, tokens: sumar({}) });
    m.agentes++;
    if (!a.tokens) m.sinConsumo = (m.sinConsumo || 0) + 1;
    m.tokens = sumar(m.tokens, a.tokens || {});
  }
  const inicio = eventos[0].ts;
  const esperaMs = gates.reduce((n, g) => n + g.esperaMs, 0);

  return {
    vacio: false,
    run: eventos[0].run,
    inicio,
    fin,
    ultimoEvento: ultimo,
    abierta: !fin,
    pasoActual: fin ? null : pasoActual,
    duracionMs: ms(inicio, fin || ahora),
    trabajoMs: [...pasos.values()].reduce((n, p) => n + p.trabajoMs, 0),
    esperaMs,
    sesiones: [...sesiones.values()],
    pasos: Object.fromEntries(pasos),
    agentes: listaAgentes,
    agentesEnCurso: listaAgentes.filter((a) => a.enCurso).length,
    tokens: listaAgentes.reduce((t, a) => sumar(t, a.tokens || {}), sumar({})),
    porModelo,
    gates,
    gatesAbiertos: gates.filter((g) => !g.respondido),
    acciones: [...acciones.values()],
    erroresRepetidos: repetidos,
    bloqueos,
    checkpoints,
    notas,
    alertas,
    // For the timeline: the raw intervals and every activity mark.
    linea: { tramos, fallas, marcas: [...new Set(eventos.map((e) => e.ts))].sort() },
  };
}

// Keep the metadata from the start, also for external agents without a Claude transcript.
function actualizarAgente(a, d, ev) {
  a.tipo = d.agent_type || d.role || a.tipo || null;
  a.nombre = d.name || a.nombre || null;
  a.modelo = d.model || a.modelo || null;
  a.proveedor = d.provider || d.runtime || a.proveedor ||
    (/codex/i.test(`${a.tipo || ''} ${ev.source || ''}`) || /^gpt-|^o[134](?:-|$)/i.test(a.modelo || '') ? 'codex' : /^claude-/i.test(a.modelo || '') ? 'claude' : null);
  if (!a.proveedor && ev.source === 'hook') a.proveedor = 'claude';
  a.paso ||= ev.step || null;
}

function fecha(iso) {
  return iso ? iso.replace('T', ' ').slice(0, 16) : '—';
}

function duracion(msTotal) {
  if (msTotal == null) return '—';
  const min = Math.round(msTotal / 60000);
  if (min < 1) return `${Math.round(msTotal / 1000)}s`;
  if (min < 60) return `${min}m`;
  const h = Math.floor(min / 60);
  return h < 24 ? `${h}h ${min % 60}m` : `${Math.floor(h / 24)}d ${h % 24}h`;
}

function miles(n) {
  if (!n) return '0';
  if (n >= 1e6) return `${(n / 1e6).toFixed(1)}M`;
  if (n >= 1e3) return `${(n / 1e3).toFixed(1)}k`;
  return String(n);
}

module.exports = { readJournal, proyectarJournal, duracion, miles };
