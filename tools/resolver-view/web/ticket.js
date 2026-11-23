// Ticket panel: draws the workflow state the server computes from the contracts in /api/ticket.
// It refreshes itself: the contracts are written by the resolver while it works.
const $ = (id) => document.getElementById(id);
const params = new URLSearchParams(location.search);
const token = params.get('t') || '';
const state = { key: params.get('k'), data: null, raw: '', selected: null };
const REFRESCO_MS = 3000;

// Step states with the semantic palette. Color never goes alone: always with the word.
const ESTADOS = {
  completo: ['Done', 'success'],
  esperando: ['Waiting for OK', 'warning'],
  atencion: ['Done with alerts', 'warning'],
  bloqueado: ['Blocked', 'error'],
  siguiente: ['Next', 'process'],
  pendiente: ['Pending', 'neutral'],
  'no-aplica': ['Not applicable', 'neutral'],
};
const ACCIONES = {
  'pending-ok': ['Pending OK', 'warning'],
  'pending-user': ['By hand', 'process'],
  ok: ['Approved', 'process'],
  done: ['Done', 'success'],
  discarded: ['Discarded', 'neutral'],
};

function h(tag, attrs = {}, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2).toLowerCase(), v);
    else if (k === 'class') el.className = v;
    else el.setAttribute(k, v === true ? '' : v);
  }
  for (const c of children.flat()) if (c !== null && c !== undefined && c !== false) el.append(c instanceof Node ? c : String(c));
  return el;
}

// replaceChildren paints false/undefined as text: conditional children are filtered here.
const fill = (el, ...xs) => el.replaceChildren(...xs.flat().filter((x) => x !== null && x !== undefined && x !== false));
const badge = (label, tone, dashed) => h('span', { class: 'badge', 'data-status': tone, 'data-dashed': dashed }, label);
const estadoBadge = (estado) => badge(...(ESTADOS[estado] || [estado, 'neutral']), estado === 'no-aplica');
const accionBadge = (estado) => badge(...(ACCIONES[estado] || [estado, 'neutral']));
const fecha = (iso) => (iso ? new Date(iso).toLocaleString(undefined, { dateStyle: 'short', timeStyle: 'short' }) : '—');

function duracion(ms) {
  if (ms === null || ms === undefined) return '—';
  const min = Math.round(ms / 60000);
  if (min < 1) return `${Math.round(ms / 1000)}s`;
  if (min < 60) return `${min}m`;
  const hs = Math.floor(min / 60);
  return hs < 24 ? `${hs}h ${min % 60}m` : `${Math.floor(hs / 24)}d ${hs % 24}h`;
}

function miles(n) {
  if (!n) return '0';
  if (n >= 1e6) return `${(n / 1e6).toFixed(1)}M`;
  if (n >= 1e3) return `${(n / 1e3).toFixed(1)}k`;
  return String(n);
}

const tokensTexto = (t) => (t ? `${miles(t.input + t.cache_write)} in · ${miles(t.cache_read)} cache · ${miles(t.output)} out` : '—');

async function api(url) {
  const res = await fetch(url, { headers: { 'x-resolver-token': token } });
  const data = await res.json();
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data;
}

function mostrarError(msg) {
  $('error').hidden = !msg;
  $('error').textContent = msg || '';
}

// ---------- loading ----------

async function cargarTickets() {
  const { tickets, backlog } = await api('/api/tickets');
  const sel = $('ticket');
  fill(sel, ...tickets.map((t) => h('option', { value: t.key }, `${t.key} · ${t.contratos} contract${t.contratos === 1 ? '' : 's'}`)));
  if (!tickets.length) return mostrarError(`No tickets with contracts in ${backlog}`);
  if (!state.key || !tickets.some((t) => t.key === state.key)) state.key = tickets[0].key;
  sel.value = state.key;
}

async function refrescar() {
  if (!state.key) return;
  try {
    const data = await api(`/api/ticket?k=${encodeURIComponent(state.key)}`);
    mostrarError(null);
    $('actualizado').textContent = `Read ${new Date().toLocaleTimeString()}`;
    const raw = JSON.stringify(data);
    if (raw === state.raw) return;
    state.raw = raw;
    // The journal knows which step the run is in; the contracts only know which one is missing. The journal wins.
    if (data.journal?.pasoActual) data.actual = data.journal.pasoActual;
    state.data = data;
    if (!state.selected || !data.pasos.some((p) => p.id === state.selected)) state.selected = data.actual || '00';
    render();
  } catch (e) {
    mostrarError(e.message);
  }
}

function elegirTicket(key) {
  state.key = key;
  state.raw = '';
  state.selected = null;
  const url = new URL(location.href);
  url.searchParams.set('k', key);
  history.replaceState(null, '', url);
  refrescar();
}

// ---------- render ----------

function render() {
  const d = state.data;
  document.title = `resolver-view · ${d.ticket}`;
  const actual = d.pasos.find((p) => p.id === d.actual);
  fill($('resumen'),
    badge(d.tipo || 'No triage', 'process'),
    h('span', {}, d.recorrido.nombre),
    h('span', {}, `· ${d.progreso.hechos}/${d.progreso.total} steps`),
    actual ? estadoBadge(actual.estado) : badge('Finished', 'success'),
  );
  renderStepper(d);
  renderLinea(d);
  renderDetalle(d);
  renderAhora(d, actual);
  renderBucles(d);
  renderJournal(d);
  renderAcciones(d);
  renderRuteo(d);
  renderAvisos(d);
}

function renderStepper(d) {
  fill($('stepper'),
    ...d.pasos.map((p) => {
      const [label, tone] = ESTADOS[p.estado] || [p.estado, 'neutral'];
      return h(
        'button',
        {
          class: 'paso',
          'data-tone': tone,
          'data-aplica': String(p.aplica),
          'data-actual': p.id === d.actual,
          'aria-current': String(p.id === state.selected),
          title: p.motivo,
          onclick: () => {
            state.selected = p.id;
            render();
          },
        },
        h('span', { class: 'num' }, `${p.id}${p.opcional ? ' (opt.)' : ''}`),
        h('span', { class: 'nom' }, p.nombre),
        h('span', { class: 'est' }, label),
        p.bucle && h('span', { class: 'bucle' }, `↻ ${p.bucle}`),
        d.journal?.pasoActual === p.id && h('span', { class: 'jr' }, '▶ running'),
      );
    }),
  );
}

function confianza(valor, umbral, ok) {
  if (typeof valor !== 'number') return h('span', { class: 'meta' }, '—');
  const tone = ok === false ? 'error' : typeof umbral === 'number' && valor < umbral ? 'warning' : 'success';
  return h(
    'div',
    { class: 'conf', 'data-tone': tone, title: typeof umbral === 'number' ? `threshold ${umbral}` : 'no threshold' },
    h('div', { class: 'barra' }, h('div', { class: 'relleno', style: `width:${Math.round(valor * 100)}%` }), typeof umbral === 'number' && h('div', { class: 'umbral', style: `left:${umbral * 100}%` })),
    h('span', { class: 'num' }, valor.toFixed(2)),
  );
}

function valorBadge(r) {
  if (r.cumple === true) return badge(r.valor, 'success');
  if (r.cumple === false) return badge(r.valor, 'error');
  return badge(r.valor, 'process');
}

function tablaRespuestas(respuestas) {
  if (!respuestas.length) return h('p', { class: 'vacio' }, 'No step-level answers.');
  return h(
    'table',
    {},
    h('thead', {}, h('tr', {}, h('th', {}, 'Question'), h('th', {}, 'Value'), h('th', {}, 'Confidence'), h('th', {}, 'How it was resolved'))),
    h(
      'tbody',
      {},
      respuestas.map((r) => {
        const q = r.pregunta || {};
        const tags = [
          q.tipo && (q.tipo === 'verificacion' ? `verification${q.esperado ? `, expects ${q.esperado}` : ''}` : 'routing'),
          r.origen === 'deterministic' && 'deterministic',
          r.usuario && 'user',
          r.resuelto === 'conservative' && `conservative${q.conservador ? ` → ${q.conservador}` : ''}`,
          r.derivada_de && `derived from ${r.derivada_de}`,
          r.bajoUmbral && 'below threshold',
        ].filter(Boolean);
        return h(
          'tr',
          {},
          h('td', {}, h('strong', {}, r.id), ' ', h('span', { class: 'texto-preg' }, q.texto || '(not in the workflow model)'), q.decide && h('div', { class: 'decide' }, q.decide)),
          h('td', {}, valorBadge(r)),
          h('td', {}, r.derivada_de || r.origen === 'deterministic' ? h('span', { class: 'meta' }, r.origen === 'deterministic' ? '1.00 (det.)' : 'derived') : confianza(r.confianza, q.umbral, r.cumple)),
          h('td', {}, h('div', { class: 'tags' }, tags.map((t) => h('span', { class: 'tag' }, t)))),
        );
      }),
    ),
  );
}

// Generic render of the artifact: each step brings its own and the panel should not need to know it.
function arbol(v, depth = 0) {
  if (v === null || v === undefined || v === '') return h('span', { class: 'vacio' }, '—');
  if (typeof v !== 'object') return h('span', {}, String(v));
  if (Array.isArray(v)) {
    if (!v.length) return h('span', { class: 'vacio' }, 'empty');
    if (v.every((x) => x && typeof x === 'object' && !Array.isArray(x))) {
      const cols = [...new Set(v.flatMap(Object.keys))];
      return h('table', {}, h('thead', {}, h('tr', {}, cols.map((c) => h('th', {}, c)))), h('tbody', {}, v.map((row) => h('tr', {}, cols.map((c) => h('td', {}, arbol(row[c], depth + 1)))))));
    }
    return h('ul', {}, v.map((x) => h('li', {}, arbol(x, depth + 1))));
  }
  const entries = Object.entries(v);
  if (!entries.length) return h('span', { class: 'vacio' }, 'empty');
  return h('dl', { class: 'arbol' }, entries.flatMap(([k, x]) => [h('dt', {}, k), h('dd', {}, arbol(x, depth + 1))]));
}

function listaAcciones(acciones, conEntidad) {
  return acciones.map((a) =>
    h('div', { class: 'accion' }, h('span', {}, a.nombre, conEntidad && a.entidad && h('span', { class: 'quien' }, ` · ${a.entidad}`)), accionBadge(a.estado)),
  );
}

function renderDetalle(d) {
  const p = d.pasos.find((x) => x.id === state.selected);
  const c = d.contratos[p.id];
  const el = $('detalle');
  const cabecera = [h('h2', {}, `${p.id} · ${p.nombre}`, estadoBadge(p.estado), p.opcional && h('span', { class: 'tag' }, 'optional')), h('p', { class: 'sub' }, p.aplica ? 'Applies: ' : 'Does not apply: ', p.motivo)];

  if (!c) {
    const texto = !p.aplica ? 'The intake left this step out of the path.' : p.estado === 'siguiente' ? 'This is the next step: it has no contract yet.' : 'It has not run yet.';
    fill(el, ...cabecera, h('p', { class: 'vacio' }, texto), ejecucion(d, p.id), workerSection(p.id), historial(d, p.id));
    return;
  }

  const kpis = h(
    'div',
    { class: 'kpis' },
    !c.entidades.length && kpi(typeof c.confianza_global === 'number' ? c.confianza_global.toFixed(2) : '—', `global confidence (threshold ${c.umbral})`),
    c.entidades.length > 0 && kpi(`${c.entidades.filter((e) => e.confianza >= c.umbral).length}/${c.entidades.length}`, `entities above ${c.umbral}`),
    kpi(String(c.respuestas.length + c.entidades.reduce((n, e) => n + e.respuestas.length, 0)), 'answers'),
    kpi(String(c.desvios.length), 'deviations'),
    kpi(String(c.acciones.filter((a) => a.estado === 'pending-ok').length), 'actions waiting for OK'),
    c.resultado && kpi(c.resultado, 'result'),
  );

  fill(el,
    ...cabecera,
    h('p', { class: 'meta' }, `${c.archivo} · modified ${fecha(c.modificado)}`),
    kpis,
    ejecucion(d, p.id),
    workerSection(p.id),
    c.alertas.length > 0 && h('div', {}, h('h3', {}, 'Alerts'), h('ul', {}, c.alertas.map((a) => h('li', {}, a)))),
    h('h3', {}, 'Decisions'),
    tablaRespuestas(c.respuestas),
    c.entidades.length > 0 && h('h3', {}, `By entity (${c.entidades.length})`),
    ...c.entidades.map((e) => {
      const tone = e.acciones.some((a) => a.estado === 'pending-ok') ? 'warning' : e.confianza < c.umbral ? 'error' : 'success';
      return h(
        'div',
        { class: 'entidad', 'data-tone': tone },
        h('h4', {}, e.id, confianza(e.confianza, c.umbral)),
        tablaRespuestas(e.respuestas),
        e.acciones.length > 0 && h('div', {}, h('h3', {}, 'Actions'), listaAcciones(e.acciones, false)),
        e.artefacto && h('div', {}, h('h3', {}, 'Artifact'), arbol(e.artefacto)),
      );
    }),
    c.evidencia && h('div', {}, h('h3', {}, 'Evidence'), arbol(c.evidencia)),
    c.acciones.some((a) => !a.entidad) && h('div', {}, h('h3', {}, 'Step actions'), listaAcciones(c.acciones.filter((a) => !a.entidad), false)),
    c.pasos_agregados.length > 0 && h('div', {}, h('h3', {}, 'Added steps'), h('p', {}, c.pasos_agregados.join(', '))),
    h('h3', {}, 'Artifact'),
    arbol(c.artefacto),
    historial(d, p.id),
  );
}

// ---------- worker panel ----------
// What the step worker did (/api/worker). It keeps its own state and timer per (step, attempt), apart from
// the page refresh: render() rebuilds the detail but the section node survives and is only reattached.
const WORKER_POLL_MS = 2000;
const worker = { el: h('section', { class: 'worker' }), cur: null };

function workerSection(id) {
  if (!worker.cur || worker.cur.step !== id) workerAbrir(id, null);
  return worker.el;
}

function workerAbrir(step, attempt) {
  if (worker.cur) clearTimeout(worker.cur.timer);
  const w = { step, attempt, events: [], total: 0, meta: null, none: false, error: null, abiertos: new Set(), todos: false, timer: null, busy: false };
  worker.cur = w;
  workerPintar(w);
  workerCargar(w);
}

async function workerCargar(w) {
  if (w.busy || worker.cur !== w) return;
  w.busy = true;
  clearTimeout(w.timer);
  w.timer = null;
  try {
    const q = new URLSearchParams({ k: state.key, step: w.step });
    if (w.attempt !== null) q.set('attempt', w.attempt);
    if (w.meta) q.set('since', w.total);
    const res = await api(`/api/worker?${q}`);
    if (worker.cur !== w) return;
    w.error = null;
    w.none = !!res.none;
    if (!res.none) {
      w.events = mergeEvents(w.events, res);
      w.total = res.total;
      w.meta = res;
      if (w.attempt === null) w.attempt = res.attempt;
    }
  } catch (e) {
    if (worker.cur !== w) return;
    w.error = e.message;
  } finally {
    w.busy = false;
  }
  workerPintar(w);
  workerAgendar(w);
}

// Polls while the run is open and the page is visible; the visibilitychange handler resumes it.
function workerAgendar(w) {
  if (worker.cur !== w || w.timer || document.visibilityState !== 'visible') return;
  if (w.meta?.finished && !w.error) return;
  if (w.none || w.error || w.meta) w.timer = setTimeout(() => workerCargar(w), WORKER_POLL_MS);
}

document.addEventListener('visibilitychange', () => {
  const w = worker.cur;
  if (w && document.visibilityState === 'visible' && !w.timer && !w.busy) workerCargar(w);
});

function workerPintar(w) {
  const m = w.meta;
  const cuerpo = [h('h3', {}, 'Worker')];
  if (w.error) cuerpo.push(h('p', { class: 'vacio' }, w.error));
  if (w.none) cuerpo.push(h('p', { class: 'vacio' }, 'No worker run for this step yet.'));
  if (!m && !w.none && !w.error) cuerpo.push(h('p', { class: 'vacio' }, 'Loading…'));
  if (m) {
    const estado = m.finished ? [m.status || 'finished', m.cause && `: ${m.cause}`].filter(Boolean).join('') : 'running';
    const tone = !m.finished ? 'process' : { done: 'success', waiting: 'warning', budget: 'warning', fail: 'error' }[m.status] || 'neutral';
    cuerpo.push(h('div', { class: 'worker-cab' }, h('span', {}, `attempt ${m.attempt} of ${m.attempts}`), badge(estado, tone)));
    if (m.attempts > 1) {
      const botones = [];
      for (let n = 1; n <= m.attempts; n++) botones.push(h('button', { class: 'ghost', 'aria-pressed': String(n === w.attempt), onclick: () => n !== w.attempt && workerAbrir(w.step, n) }, String(n)));
      cuerpo.push(h('div', { class: 'worker-intentos' }, 'attempt', ...botones));
    }
    if (m.transcript) cuerpo.push(h('p', { class: 'meta' }, m.transcript));
    const ocultos = w.todos ? 0 : Math.max(0, w.events.length - WORKER_MAX_EVENTS);
    if (ocultos) cuerpo.push(h('button', { class: 'ghost', onclick: () => { w.todos = true; workerPintar(w); } }, `show earlier (${ocultos})`));
    const lista = h('ol', { class: 'worker-eventos' });
    w.events.forEach((ev, i) => i >= ocultos && lista.append(workerEvento(w, ev, i)));
    cuerpo.push(lista);
    if (!w.events.length) cuerpo.push(h('p', { class: 'vacio' }, 'No events yet.'));
    if (m.stderr) cuerpo.push(h('h3', {}, 'stderr'), h('pre', { class: 'worker-salida' }, m.stderr));
  }
  fill(worker.el, ...cuerpo);
}

function workerEvento(w, ev, i) {
  const hora = ev.ts ? new Date(ev.ts).toLocaleTimeString([], { hour12: false }) : '';
  if (ev.kind === 'text') return h('li', { class: 'worker-ev worker-texto' }, h('span', { class: 'hora' }, hora), h('span', {}, `› ${ev.text}`));
  const filas = [h('div', { class: 'worker-linea' }, h('span', { class: 'hora' }, hora), h('b', { class: ev.error ? 'error' : '' }, ev.error ? '✗ ' : '', ev.tool), h('code', { class: 'worker-entrada' }, ev.input ?? ''))];
  if (ev.output === null || ev.output === undefined) filas.push(h('div', { class: 'meta' }, 'running…'));
  else if (ev.output !== '') {
    const abierto = w.abiertos.has(i);
    const r = recortarSalida(ev.output, abierto);
    filas.push(h('pre', { class: 'worker-salida' }, r.text));
    if (r.recortado || abierto) filas.push(h('button', { class: 'ghost', onclick: () => { abierto ? w.abiertos.delete(i) : w.abiertos.add(i); workerPintar(w); } }, abierto ? 'collapse' : `show all (${r.lines} lines)`));
    if (ev.truncated) filas.push(h('div', { class: 'meta' }, '(output cut at 20000 chars)'));
  }
  return h('li', { class: 'worker-ev', 'data-error': ev.error ? 'true' : null }, ...filas);
}

// What the journal recorded for the step: attempts, time and the agents that ran in it.
function ejecucion(d, id) {
  const j = d.journal;
  const r = j?.pasos?.[id];
  if (!r) return null;
  const agentes = j.agentes.filter((a) => a.paso === id);
  const errores = j.erroresRepetidos.filter((e) => e.paso === id);
  return h(
    'div',
    {},
    h('h3', {}, 'Execution'),
    h(
      'div',
      { class: 'kpis' },
      kpi(String(r.intentos), r.reabiertoPor ? `attempts (reopened by ${r.reabiertoPor})` : 'attempts'),
      kpi(duracion(r.trabajoMs), r.enCurso ? 'running' : 'in the step'),
      kpi(String(r.agentes), 'agents'),
      kpi(String(r.errores), 'tool errors'),
    ),
    agentes.length > 0 &&
      h(
        'table',
        {},
        h('thead', {}, h('tr', {}, h('th', {}, 'Agent'), h('th', {}, 'Provider'), h('th', {}, 'Model'), h('th', {}, 'Duration'), h('th', {}, 'Tools'), h('th', {}, 'Tokens'), h('th', {}, 'Last message'))),
        h(
          'tbody',
          {},
          agentes.map((a) =>
            h(
              'tr',
              {},
              h('td', {}, a.nombre || a.tipo || a.id, a.corridas > 1 && h('span', { class: 'meta' }, ` ×${a.corridas}`)),
              h('td', {}, a.proveedor || '—'),
              h('td', {}, a.modelo || '—'),
              h('td', {}, a.enCurso ? badge('Running', 'process') : duracion(a.duracionMs)),
              h('td', {}, a.toolCalls ?? '—'),
              h('td', { class: 'meta' }, tokensTexto(a.tokens)),
              h('td', { class: 'texto-preg' }, a.ultimoMensaje || '—'),
            ),
          ),
        ),
      ),
    errores.length > 0 && h('ul', {}, errores.map((e) => h('li', {}, badge(e.checkpoint ? 'With checkpoint' : 'No checkpoint', e.checkpoint ? 'warning' : 'error'), ` ${e.tool} ×${e.ocurrencias}: ${e.error}`))),
  );
}

// ---------- timeline ----------

const SVGNS = 'http://www.w3.org/2000/svg';
function s(tag, attrs = {}, ...children) {
  const el = document.createElementNS(SVGNS, tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2).toLowerCase(), v);
    else el.setAttribute(k, v === true ? '' : v);
  }
  for (const c of children.flat()) if (c !== null && c !== undefined && c !== false) el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  return el;
}
const tip = (texto) => s('title', {}, texto);

const PAUSA_MS = 30 * 60000;
const PAUSA_PX = 30;
const ETIQUETA_PX = 150;
const TONO_TRAMO = { hecho: 'success', done: 'success', 'esperando-usuario': 'warning', 'waiting-user': 'warning', bloqueado: 'error', blocked: 'error', corte: 'error', cut: 'error', interrumpido: 'warning', interrupted: 'warning' };

// Piecewise scale: active time is proportional and every gap without events longer than
// PAUSA_MS takes a fixed width. A run spans days; without this the bars would be lines.
function escalaTiempo(marcas, hasta, ancho) {
  const ts = [...new Set([...marcas.map(Date.parse), hasta])].sort((a, b) => a - b);
  const segs = [];
  let activo = 0;
  for (let i = 0; i < ts.length - 1; i++) {
    const pausa = ts[i + 1] - ts[i] > PAUSA_MS;
    segs.push({ desde: ts[i], hasta: ts[i + 1], pausa });
    if (!pausa) activo += ts[i + 1] - ts[i];
  }
  const k = Math.max(0, ancho - segs.filter((x) => x.pausa).length * PAUSA_PX) / Math.max(activo, 1);
  let x0 = 0;
  for (const sg of segs) {
    sg.x = x0;
    sg.w = sg.pausa ? PAUSA_PX : (sg.hasta - sg.desde) * k;
    x0 += sg.w;
  }
  const x = (iso) => {
    const t = Date.parse(iso);
    if (!segs.length || t <= ts[0]) return 0;
    for (const sg of segs) if (t <= sg.hasta) return sg.x + ((t - sg.desde) / (sg.hasta - sg.desde)) * sg.w;
    return x0;
  };
  return { x, segs, inicio: ts[0], fin: ts[ts.length - 1], ancho: x0 };
}

// Spreads intervals over sub-lanes so they do not overlap.
function carriles(items) {
  const finales = [];
  for (const it of [...items].sort((a, b) => a.x0 - b.x0)) {
    let i = finales.findIndex((f) => f <= it.x0);
    if (i === -1) i = finales.push(0) - 1;
    finales[i] = it.x1 + 2;
    it.carril = i;
  }
  return finales.length;
}

function renderLinea(d) {
  const el = $('linea');
  const j = d.journal;
  if (!j || j.vacio || !j.linea.marcas.length) {
    el.hidden = true;
    return;
  }
  el.hidden = false;
  const ancho = Math.max(300, el.clientWidth - 28 - ETIQUETA_PX - 10);
  const hasta = j.fin ? Date.parse(j.fin) : Date.now();
  const e = escalaTiempo(j.linea.marcas, hasta, ancho);
  const X = (iso) => ETIQUETA_PX + e.x(iso);
  const finIso = new Date(hasta).toISOString();
  const nombre = (id) => d.pasos.find((p) => p.id === id)?.nombre || '';

  const filas = [];
  const ids = [...new Set([...j.linea.tramos.map((t) => t.paso), ...j.agentes.map((a) => a.paso), ...j.gates.map((g) => g.paso)].filter((p) => p !== undefined))];
  const orden = (id) => j.linea.tramos.find((t) => t.paso === id)?.inicio || j.agentes.find((a) => a.paso === id)?.inicio || '9';
  ids.sort((a, b) => orden(a).localeCompare(orden(b)));

  let y = 22;
  const cuerpo = [];
  // Sessions on top: they show when someone was working.
  cuerpo.push(s('text', { x: 0, y: y + 9, class: 'eje' }, 'Sessions'));
  for (const se of j.sesiones) {
    const x0 = X(se.inicio);
    cuerpo.push(s('rect', { class: 'sesion', 'data-tone': 'neutral', x: x0, y: y + 2, width: Math.max(2, X(se.fin || se.ultimo) - x0), height: 8, rx: 2 }, tip(`Session ${se.id}\n${fecha(se.inicio)} → ${se.fin ? fecha(se.fin) : 'no end recorded'}`)));
  }
  y += 22;

  for (const id of ids) {
    const top = y;
    const agentes = j.agentes
      .filter((a) => a.paso === id && a.inicio)
      .map((a) => ({ a, x0: X(a.inicio), x1: X(a.fin || (a.enCurso ? finIso : a.inicio)) }));
    const subcarriles = carriles(agentes);
    const gates = j.gates.filter((g) => g.paso === id);
    const alto = 18 + (gates.length ? 9 : 0) + subcarriles * 8 + 6;
    if (state.selected === id) cuerpo.push(s('rect', { class: 'fila-sel', x: 0, y: top - 3, width: ETIQUETA_PX + e.ancho + 4, height: alto, rx: 4 }));
    cuerpo.push(s('line', { class: 'guia', x1: 0, x2: ETIQUETA_PX + e.ancho, y1: top + alto - 3, y2: top + alto - 3 }));
    cuerpo.push(
      s('text', { x: 0, y: top + 11, class: 'fila-et', onclick: () => { if (id) { state.selected = id; render(); } } }, (id ? `${id} ${nombre(id)}` : 'No step attached').slice(0, 24), tip(id ? `See step ${id}` : 'Activity without a recorded step')),
    );

    for (const t of j.linea.tramos.filter((x) => x.paso === id)) {
      const x0 = X(t.inicio);
      const tone = t.abierto ? 'process' : TONO_TRAMO[t.resultado] || 'neutral';
      const estado = t.abierto ? 'running' : t.resultado;
      cuerpo.push(
        s('rect', { class: 'tramo', 'data-tone': tone, 'data-abierto': t.abierto, x: x0, y: top, width: Math.max(3, X(t.fin) - x0), height: 14, rx: 3 },
          tip(`${id} · attempt ${t.intento} · ${estado}\n${fecha(t.inicio)} → ${t.abierto ? 'ongoing' : fecha(t.fin)} (${duracion(Date.parse(t.fin) - Date.parse(t.inicio))})`)),
      );
      if (t.intento > 1) cuerpo.push(s('text', { x: x0 + 3, y: top + 11, class: 'eje' }, `#${t.intento}`));
    }
    for (const f of j.linea.fallas.filter((x) => x.paso === id)) {
      cuerpo.push(s('circle', { class: 'falla', 'data-repetido': f.repetido, cx: X(f.ts), cy: top + 7, r: f.repetido ? 4.5 : 3.5 }, tip(`${f.tool} error${f.repetido ? ' (repeated)' : ''}\n${f.error}`)));
    }
    let yy = top + 18;
    if (gates.length) {
      for (const g of gates) {
        const x0 = X(g.abierto);
        cuerpo.push(
          s('rect', { class: 'espera', x: x0, y: yy, width: Math.max(3, X(g.respondido || finIso) - x0), height: 6, rx: 2 },
            tip(`Waiting for the user · ${g.tipo}${g.pregunta ? `: ${g.pregunta}` : ''}\n${duracion(g.esperaMs)}${g.respondido ? ` · answered ${g.respuesta ?? ''}` : ' · no answer'}`)),
        );
      }
      yy += 9;
    }
    for (const { a, x0, x1, carril } of agentes) {
      cuerpo.push(
        s('rect', { class: 'agente', 'data-tone': a.enCurso ? 'process' : 'neutral', x: x0, y: yy + carril * 8, width: Math.max(3, x1 - x0), height: 6, rx: 2 },
          tip(`${a.nombre || a.tipo || a.id} · ${a.proveedor || 'unknown provider'} · ${a.modelo || 'unknown model'}\n${a.enCurso ? 'running' : duracion(a.duracionMs)} · ${a.toolCalls ?? '—'} tools · ${tokensTexto(a.tokens)}${a.ultimoMensaje ? `\n${a.ultimoMensaje}` : ''}`)),
      );
    }
    for (const b of j.bloqueos.filter((x) => x.paso === id)) {
      const x0 = X(b.desde);
      cuerpo.push(s('rect', { class: 'bloqueo', 'data-tone': 'error', x: x0, y: top + 15, width: Math.max(3, X(b.hasta || finIso) - x0), height: 3 }, tip(`Blocked: ${b.causa}${b.detalle ? ` · ${b.detalle}` : ''}`)));
    }
    y += alto + 4;
  }

  // Axis: start, compressed pauses with their duration, and end.
  const eje = [s('text', { x: ETIQUETA_PX, y: 12, class: 'eje' }, fecha(new Date(e.inicio).toISOString()))];
  const ultima = e.segs[e.segs.length - 1];
  for (const sg of e.segs.filter((x) => x.pausa)) {
    const cx = ETIQUETA_PX + sg.x + sg.w / 2;
    eje.push(s('line', { class: 'pausa', x1: cx, x2: cx, y1: 16, y2: y }, tip(`Pause with no activity: ${fecha(new Date(sg.desde).toISOString())} → ${fecha(new Date(sg.hasta).toISOString())}`)));
    // The label of the last pause merges with the end label so they do not overlap.
    if (sg !== ultima) eje.push(s('text', { x: cx, y: 12, class: 'eje', 'text-anchor': 'middle' }, duracion(sg.hasta - sg.desde)));
  }
  const quieto = ultima?.pausa ? ` · ${duracion(ultima.hasta - ultima.desde)} idle` : '';
  eje.push(s('text', { x: ETIQUETA_PX + e.ancho, y: 12, class: 'eje', 'text-anchor': 'end' }, `${j.fin ? fecha(j.fin) : 'now'}${quieto}`));

  const svg = s(
    'svg',
    { viewBox: `0 0 ${ETIQUETA_PX + e.ancho + 6} ${y}`, height: y, role: 'img', 'aria-label': 'Run timeline' },
    s('defs', {}, s('pattern', { id: 'rayado', width: 5, height: 5, patternUnits: 'userSpaceOnUse', patternTransform: 'rotate(45)' }, s('rect', { width: 2.5, height: 5, fill: 'var(--status-warning)' }))),
    ...eje,
    ...cuerpo,
  );
  fill(el,
    h('h3', {}, 'Timeline', h('span', { class: 'meta' }, `${duracion(j.duracionMs)} total · ${duracion(j.trabajoMs)} in steps · ${duracion(j.esperaMs)} waiting for the user · pauses over 30 min are compressed`)),
    svg,
    h('div', { class: 'leyenda' },
      badge('Step running', 'process'), badge('Step done', 'success'), badge('Waiting or interrupted', 'warning'), badge('Blocked or error', 'error'),
      h('span', { class: 'meta' }, 'Thin bars: agents (grey) and user waits (striped). Red dots: tool errors; with a border, repeated ones.'),
    ),
  );
}

function renderJournal(d) {
  const j = d.journal;
  if (!j) return fill($('journal'), h('h3', {}, 'Run'), h('p', { class: 'vacio' }, 'No journal: the run was not opened with `journal start`.'));
  if (j.vacio) return fill($('journal'), h('h3', {}, 'Run'), h('p', { class: 'vacio' }, 'The journal is empty.'));
  fill($('journal'),
    h('h3', {}, 'Run'),
    h('div', { class: 'accion' }, h('span', {}, `${j.sesiones.length} session${j.sesiones.length === 1 ? '' : 's'} · since ${fecha(j.inicio)}`), j.abierta ? badge(j.pasoActual ? `In ${j.pasoActual}` : 'Open', 'process') : badge('Closed', 'success')),
    h('div', { class: 'accion' }, h('span', {}, 'Total'), h('span', {}, duracion(j.duracionMs))),
    h('div', { class: 'accion' }, h('span', {}, 'In steps'), h('span', {}, duracion(j.trabajoMs))),
    h('div', { class: 'accion' }, h('span', {}, 'Waiting for the user'), h('span', {}, duracion(j.esperaMs))),
    h('div', { class: 'accion' }, h('span', {}, `Agents${j.agentesEnCurso ? ` (${j.agentesEnCurso} running)` : ''}`), h('span', {}, String(j.agentes.length))),
    ...Object.entries(j.porModelo).map(([m, x]) => h('div', { class: 'accion' }, h('span', { class: 'quien' }, `${m === 'no data' ? 'Model not recorded' : m} · ${x.agentes}${x.sinConsumo ? ` (${x.sinConsumo} not closed)` : ''}`), h('span', { class: 'meta' }, x.sinConsumo === x.agentes ? 'Usage not available' : `${tokensTexto(x.tokens)}${x.sinConsumo ? ' · partial' : ''}`))),
    j.gatesAbiertos.length > 0 && h('div', {}, h('h3', {}, 'Waiting for the user'), h('ul', {}, j.gatesAbiertos.map((g) => h('li', {}, h('strong', {}, `${g.paso ?? ''} ${g.tipo}`), ` for ${duracion(g.esperaMs)}`, g.pregunta && `: ${g.pregunta}`)))),
    j.alertas.length > 0 && h('div', {}, h('h3', {}, 'Alerts'), h('ul', {}, j.alertas.map((a) => h('li', {}, a)))),
  );
}

const kpi = (v, l) => h('div', { class: 'kpi' }, h('div', { class: 'v' }, v), h('div', { class: 'l' }, l));

function historial(d, id) {
  const versiones = d.historial[id];
  if (!versiones?.length) return null;
  return h('div', {}, h('h3', {}, `Previous versions (${versiones.length})`), h('ul', {}, versiones.map((v) => h('li', {}, `${v.archivo} · ${fecha(v.modificado)}${v.error ? ' · invalid JSON' : ''}`))));
}

function renderAhora(d, actual) {
  if (!actual) return fill($('ahora'), h('h3', {}, 'Now'), h('div', { class: 'ahora-titulo' }, 'Path finished'));
  const c = d.contratos[actual.id];
  const pendientes = c ? c.acciones.filter((a) => a.estado === 'pending-ok') : [];
  const que = {
    esperando: `Waiting for your OK on ${pendientes.length} ${pendientes.length === 1 ? 'action' : 'actions'}.`,
    bloqueado: `Blocked: ${c?.resultado || 'see alerts'}.`,
    atencion: 'The contract has alerts to review.',
    siguiente: 'Ready to run: it has no contract yet.',
  }[actual.estado];
  const j = d.journal;
  const enCurso = j?.pasoActual === actual.id;
  const gates = enCurso ? j.gatesAbiertos.filter((g) => g.paso === actual.id) : [];
  const trabajando = enCurso ? j.agentes.filter((a) => a.enCurso && a.paso === actual.id).length : 0;
  const ahoraJournal = !enCurso
    ? null
    : gates.length
      ? `Waiting for your answer (${gates.map((g) => g.tipo).join(', ')}) for ${duracion(Math.max(...gates.map((g) => g.esperaMs)))}.`
      : trabajando
        ? `${trabajando} agent${trabajando === 1 ? '' : 's'} working.`
        : `Running for ${duracion(j.pasos[actual.id]?.trabajoMs)}.`;
  fill($('ahora'),
    h('h3', {}, 'Now'),
    h('div', { class: 'ahora-titulo' }, `${actual.id} · ${actual.nombre}`),
    enCurso ? badge(gates.length ? 'Waiting for your answer' : 'Running', gates.length ? 'warning' : 'process') : estadoBadge(actual.estado),
    ahoraJournal && h('p', {}, ahoraJournal),
    d.accionSiguiente && h('p', {}, 'Next action: ', h('code', {}, d.accionSiguiente)),
    h('p', {}, enCurso && c ? `Previous contract: ${(ESTADOS[actual.estado] || [actual.estado])[0].toLowerCase()}. ${que || ''}` : que),
    c?.alertas.length > 0 && h('ul', {}, c.alertas.map((a) => h('li', {}, a))),
  );
}

const FASES_BUCLE = { accepted: 'success', escalated: 'error' };

// The build loop: iteration, phase, last checks and the blockers still open (the engine keeps them in loop-<id>.json).
function renderBucles(d) {
  if (!d.bucles?.length) return fill($('bucles'));
  fill($('bucles'), h('h3', {}, 'Build loop'), ...d.bucles.map((l) => h('div', { class: 'bucle-item' },
    h('div', {}, h('strong', {}, l.id), ` · iteration ${l.iteracion}/${l.maximo} `, badge(l.fase, FASES_BUCLE[l.fase] || 'process')),
    l.checks.length > 0 && h('p', {}, 'Checks: ', l.checks.map((c, i) => [i > 0 && ', ', `${c.id} `, badge(c.status, c.status === 'pass' ? 'success' : 'error')])),
    l.bloqueantes.length > 0 && h('ul', {}, l.bloqueantes.slice(0, 5).map((b) => h('li', {}, h('strong', {}, `${b.id} `), b.issue.slice(0, 70))), l.bloqueantes.length > 5 && h('li', { class: 'vacio' }, `… ${l.bloqueantes.length - 5} more`)),
    l.escalacion && h('p', {}, 'Escalation: ', l.escalacion),
  )));
}

function renderAcciones(d) {
  if (!d.acciones.length) return fill($('acciones'));
  const orden = { 'pending-ok': 0, 'pending-user': 1, ok: 2, done: 3, discarded: 4 };
  const acciones = [...d.acciones].sort((a, b) => (orden[a.estado] ?? 9) - (orden[b.estado] ?? 9));
  fill($('acciones'), h('h3', {}, 'Outbound actions'), ...acciones.map((a) => h('div', { class: 'accion' }, h('span', {}, h('span', { class: 'quien' }, `${a.paso} `), a.nombre, a.entidad && h('span', { class: 'quien' }, ` · ${a.entidad}`)), accionBadge(a.estado))));
}

function renderRuteo(d) {
  const intake = d.contratos['00'];
  if (!intake) return fill($('ruteo'), h('h3', {}, 'Routing'), h('p', { class: 'vacio' }, 'No intake contract: there is no triage.'));
  const condicionales = d.pasos.filter((p) => p.opcional || !p.aplica);
  fill($('ruteo'),
    h('h3', {}, 'Why this path'),
    h('p', {}, `${d.tipo ?? '—'} → ${d.recorrido.nombre}`),
    h('ul', {}, condicionales.map((p) => h('li', {}, h('strong', {}, `${p.id} ${p.aplica ? 'is in' : 'is out'}`), `: ${p.motivo}`))),
  );
}

function renderAvisos(d) {
  if (!d.avisos.length) return fill($('avisos'));
  fill($('avisos'), h('h3', {}, `Contract warnings (${d.avisos.length})`), h('ul', {}, d.avisos.map((a) => h('li', {}, h('span', { class: 'meta' }, `${a.donde}: `), a.texto))));
}

// ---------- theme ----------

function setTheme(theme) {
  document.documentElement.dataset.theme = theme;
  localStorage.setItem('resolver-view-theme', theme);
}

$('tema').addEventListener('click', () => setTheme(document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark'));
setTheme(localStorage.getItem('resolver-view-theme') || (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'));
$('volver').href = `/?t=${encodeURIComponent(token)}`;
$('ticket').addEventListener('change', (e) => elegirTicket(e.target.value));
addEventListener('resize', () => state.data && renderLinea(state.data));

(async () => {
  if (!token) return mostrarError('The token is missing from the URL: open the one printed by `resolver-view url`.');
  try {
    await cargarTickets();
  } catch (e) {
    return mostrarError(e.message);
  }
  await refrescar();
  setInterval(refrescar, REFRESCO_MS);
})();
