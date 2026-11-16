// resolver-view UI. All the state lives in the server: here the snapshot is drawn and the events
// that arrive over SSE are applied.
const $ = (id) => document.getElementById(id);
const token = new URLSearchParams(location.search).get('t') || '';
const state = { model: null, modelError: null, messages: [], focus: null, delivered: 0, selected: null, recorrido: null };
let cy = null;

// Model states with the semantic palette. Color never goes alone: always with the word.
const ESTADOS = {
  escrito: ['Written', 'success'],
  'en-curso': ['In progress', 'process'],
  propuesta: ['Proposed', 'process', true],
  pendiente: ['Pending', 'neutral'],
  anticipo: ['Preview', 'neutral', true],
  incoherencia: ['Inconsistency', 'warning'],
};

function h(tag, attrs = {}, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2).toLowerCase(), v);
    else if (k === 'class') el.className = v;
    else if (k === 'html') el.innerHTML = v;
    else el.setAttribute(k, v === true ? '' : v);
  }
  for (const c of children.flat()) if (c !== null && c !== undefined && c !== false) el.append(c instanceof Node ? c : String(c));
  return el;
}

const badge = (estado) => {
  const [label, tone, dashed] = ESTADOS[estado] || [estado || '—', 'neutral'];
  return h('span', { class: 'badge', 'data-status': tone, 'data-dashed': dashed }, label);
};

const cssVar = (name) => getComputedStyle(document.documentElement).getPropertyValue(name).trim();

async function api(method, url, body) {
  const res = await fetch(url, { method, headers: { 'Content-Type': 'application/json', 'x-resolver-token': token }, body: body && JSON.stringify(body) });
  const data = await res.json();
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data;
}

// ---------- connection ----------

function connect() {
  const es = new EventSource(`/api/events?t=${encodeURIComponent(token)}`);
  const on = (type, fn) => es.addEventListener(type, (e) => fn(JSON.parse(e.data)));
  es.onopen = () => setConexion('Connected', 'success');
  es.onerror = () => setConexion('Disconnected', 'error');
  on('snapshot', (s) => {
    Object.assign(state, { messages: s.messages, focus: s.focus, delivered: s.delivered });
    applyModel(s.model);
    renderChat();
  });
  on('model', applyModel);
  on('focus', (f) => {
    state.focus = f;
    if (f) state.selected = f.paso;
    renderFocus();
    renderMap();
    renderDetalle();
  });
  on('message', (m) => {
    state.messages.push(m);
    renderChat();
  });
  on('delivered', (id) => {
    state.delivered = id;
    renderChat();
  });
}

function setConexion(label, tone) {
  const el = $('conexion');
  el.textContent = label;
  el.dataset.status = tone;
}

function applyModel({ model, error }) {
  state.model = model;
  const aviso = $('error-modelo');
  aviso.hidden = !error;
  aviso.textContent = error ? `The workflow has an error and the last valid version is shown. ${error}` : '';
  if (!model) return;
  $('titulo').textContent = model.titulo || 'resolver-view';
  const select = $('recorrido');
  const ids = (model.recorridos || []).map((r) => r.id);
  if (!ids.includes(state.recorrido)) state.recorrido = ids[0] || null;
  select.replaceChildren(...(model.recorridos || []).map((r) => h('option', { value: r.id, selected: r.id === state.recorrido }, r.nombre)));
  if (!state.selected) state.selected = state.focus?.paso || model.pasos?.[0]?.id;
  renderFocus();
  buildMap();
  renderLeyenda();
  renderDetalle();
}

// ---------- map ----------

const stripOpt = (id) => id.replace(/\?$/, '');

// Edges of a path. An optional step ("09?") is joined with a dashed line and the shortcut that
// skips it is added too.
function recorridoEdges(r) {
  const seq = r.pasos;
  const edges = [];
  for (let i = 0; i < seq.length - 1; i++) {
    const a = seq[i];
    const b = seq[i + 1];
    edges.push({ source: stripOpt(a), target: stripOpt(b), opcional: a.endsWith('?') || b.endsWith('?') });
    if (b.endsWith('?') && seq[i + 2]) edges.push({ source: stripOpt(a), target: stripOpt(seq[i + 2]), atajo: true });
  }
  return edges;
}

function buildMap() {
  const { model } = state;
  if (!model || typeof cytoscape === 'undefined') return;
  if (window.cytoscapeDagre && !buildMap.registered) {
    cytoscape.use(window.cytoscapeDagre);
    buildMap.registered = true;
  }
  const nodes = model.pasos.map((p) => ({ data: { id: p.id, label: `${p.id} · ${p.nombre}\n${(ESTADOS[p.estado] || [p.estado])[0]}`, estado: p.estado } }));
  // The layout is computed from the union of all paths so nodes do not jump when switching.
  const all = new Map();
  for (const r of model.recorridos || []) for (const e of recorridoEdges(r)) all.set(`${e.source}>${e.target}`, e);
  const known = new Set(model.pasos.map((p) => p.id));
  const edges = [...all.values()].filter((e) => known.has(e.source) && known.has(e.target)).map((e) => ({ data: { id: `${e.source}>${e.target}`, ...e } }));

  if (cy) cy.destroy();
  cy = cytoscape({
    container: $('mapa'),
    elements: [...nodes, ...edges],
    layout: { name: window.cytoscapeDagre ? 'dagre' : 'breadthfirst', rankDir: 'LR', nodeSep: 18, rankSep: 46 },
    wheelSensitivity: 0.2,
    style: mapStyle(),
  });
  cy.on('tap', 'node', (e) => {
    state.selected = e.target.id();
    renderMap();
    renderDetalle();
  });
  renderMap();
}

function mapStyle() {
  const tone = (estado) => cssVar(`--status-${(ESTADOS[estado] || [, 'neutral'])[1]}`);
  return [
    {
      selector: 'node',
      style: {
        shape: 'round-rectangle',
        width: 150,
        height: 46,
        label: 'data(label)',
        'text-wrap': 'wrap',
        'text-valign': 'center',
        'font-size': 11,
        color: cssVar('--ink'),
        'background-color': cssVar('--bg-raised'),
        'border-width': 2,
        'border-color': (n) => tone(n.data('estado')),
        'border-style': (n) => (ESTADOS[n.data('estado')] || [])[2] ? 'dashed' : 'solid',
      },
    },
    { selector: 'node.fuera', style: { opacity: 0.3 } },
    { selector: 'node.seleccionado', style: { 'background-color': cssVar('--accent-soft') } },
    { selector: 'node.foco', style: { 'border-width': 4, 'border-color': cssVar('--accent') } },
    { selector: 'edge', style: { width: 1.5, 'curve-style': 'bezier', 'target-arrow-shape': 'triangle', 'line-color': cssVar('--ink-faint'), 'target-arrow-color': cssVar('--ink-faint'), 'arrow-scale': 0.8 } },
    { selector: 'edge[?opcional]', style: { 'line-style': 'dashed' } },
    { selector: 'edge[?atajo]', style: { 'line-style': 'dotted', opacity: 0.6 } },
    { selector: 'edge.oculta', style: { display: 'none' } },
  ];
}

function renderMap() {
  if (!cy || !state.model) return;
  const r = (state.model.recorridos || []).find((x) => x.id === state.recorrido);
  const enRecorrido = new Set(r ? r.pasos.map(stripOpt) : state.model.pasos.map((p) => p.id));
  const aristas = new Set(r ? recorridoEdges(r).map((e) => `${e.source}>${e.target}`) : []);
  cy.batch(() => {
    cy.nodes().forEach((n) => {
      n.toggleClass('fuera', !enRecorrido.has(n.id()));
      n.toggleClass('seleccionado', n.id() === state.selected);
      n.toggleClass('foco', n.id() === state.focus?.paso);
    });
    cy.edges().forEach((e) => e.toggleClass('oculta', !aristas.has(e.id())));
  });
}

function renderLeyenda() {
  $('leyenda').replaceChildren(
    ...['escrito', 'en-curso', 'propuesta', 'pendiente', 'anticipo'].map((e) => badge(e)),
    h('span', { class: 'foco' }, 'Thick border: step in focus · dashed: optional step'),
  );
}

function renderFocus() {
  const f = state.focus;
  const paso = f && state.model?.pasos.find((p) => p.id === f.paso);
  $('foco').textContent = f ? `In focus: ${f.paso}${paso ? ` · ${paso.nombre}` : ''}${f.parte ? ` — ${f.parte}` : ''}` : '';
}

// ---------- step detail ----------

function renderDetalle() {
  const { model, selected } = state;
  const el = $('detalle');
  const paso = model?.pasos.find((p) => p.id === selected);
  if (!paso) return el.replaceChildren(h('p', { class: 'foco' }, 'Pick a step on the map.'));

  const preguntas = (model.preguntas || []).filter((q) => q.paso === paso.id);
  const anticipos = (model.anticipos || []).filter((a) => a.paso === paso.id);
  const partes = Object.entries(paso.partes || {});

  // replaceChildren would paint "undefined" or "0": empty sections are filtered out first.
  const secciones = [
    h('h2', {}, `${paso.id} · ${paso.nombre}`, badge(paso.estado)),
    paso.aplica && h('p', {}, h('strong', {}, 'Applies: '), paso.aplica),
    paso.nota && h('p', { class: 'foco' }, paso.nota),
    partes.length && h('h3', {}, 'Parts'),
    partes.length && h('div', { class: 'partes' }, partes.map(([nombre, estado]) => h('span', {}, `${nombre} `, badge(estado)))),
    preguntas.length && h('h3', {}, 'Questions'),
    preguntas.length &&
      h(
        'table',
        {},
        h('thead', {}, h('tr', {}, ['Id', 'Question', 'Values', 'Type', 'Expected / what it decides', 'Threshold', 'Status'].map((t) => h('th', {}, t)))),
        h(
          'tbody',
          {},
          preguntas.map((q) =>
            h(
              'tr',
              {},
              h('td', {}, h('strong', {}, q.id)),
              h('td', {}, q.texto),
              h('td', {}, (q.valores || []).join(' · ')),
              h('td', {}, q.tipo === 'ruteo' ? 'Routing' : q.tipo === 'derivada' ? 'Derived' : 'Verification'),
              h('td', {}, [q.esperado && `Expected ${q.esperado}`, q.decide, q.conservador && `Conservative: ${q.conservador}`].filter(Boolean).join('. ')),
              h('td', {}, q.umbral ?? '—'),
              h('td', {}, badge(q.estado)),
            ),
          ),
        ),
      ),
    anticipos.length && h('h3', {}, 'Open previews and proposals'),
    anticipos.length && h('ul', {}, anticipos.map((a) => h('li', {}, badge(a.estado || 'anticipo'), ' ', a.texto))),
  ];
  el.replaceChildren(...secciones.filter((s) => s instanceof Node));
}

// ---------- chat ----------

function renderChat() {
  const box = $('mensajes');
  const atBottom = box.scrollHeight - box.scrollTop - box.clientHeight < 40;
  const replies = new Map();
  for (const m of state.messages) if (m.replyTo) replies.set(m.replyTo, m);

  box.replaceChildren(
    ...state.messages.map((m) => {
      const respuesta = replies.get(m.id);
      const meta =
        m.from === 'agent'
          ? `Session · #${m.id}`
          : `You · #${m.id} · ${m.id <= state.delivered ? 'read by the session' : 'queued'}`;
      return h(
        'div',
        { class: `msg ${m.from}` },
        h('div', { class: 'meta' }, meta, ' · ', new Date(m.ts).toLocaleTimeString()),
        h('div', { html: window.renderMarkdown(m.text) }),
        m.choices &&
          h(
            'div',
            { class: 'opciones' },
            m.choices.map((c) =>
              h(
                'button',
                {
                  type: 'button',
                  class: respuesta?.text === c ? 'elegida' : '',
                  disabled: Boolean(respuesta),
                  onclick: () => enviar(c, m.id),
                },
                c,
              ),
            ),
          ),
      );
    }),
  );
  if (atBottom) box.scrollTop = box.scrollHeight;
}

async function enviar(text, replyTo) {
  try {
    await api('POST', '/api/messages', { text, replyTo });
  } catch (e) {
    alertInline(e.message);
  }
}

function alertInline(msg) {
  $('mensajes').append(h('div', { class: 'aviso' }, msg));
}

$('form').addEventListener('submit', (e) => {
  e.preventDefault();
  const text = $('texto').value.trim();
  if (!text) return;
  $('texto').value = '';
  // If the session's last question with options is still unanswered, free text answers it.
  const abierta = [...state.messages].reverse().find((m) => m.from === 'agent' && m.choices);
  const respondida = abierta && state.messages.some((m) => m.replyTo === abierta.id);
  enviar(text, abierta && !respondida ? abierta.id : undefined);
});

$('texto').addEventListener('keydown', (e) => {
  if (e.key === 'Enter' && !e.shiftKey) {
    e.preventDefault();
    $('form').requestSubmit();
  }
});

$('recorrido').addEventListener('change', (e) => {
  state.recorrido = e.target.value;
  renderMap();
});

// ---------- theme ----------

function setTheme(theme) {
  document.documentElement.dataset.theme = theme;
  localStorage.setItem('resolver-view-theme', theme);
  if (cy) cy.style(mapStyle());
}

$('tema').addEventListener('click', () => setTheme(document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark'));
setTheme(localStorage.getItem('resolver-view-theme') || (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'));

$('tickets').href = `/ticket.html?t=${encodeURIComponent(token)}`;
if (!token) alertInline('The token is missing from the URL: open the one printed by `resolver-view url`.');
connect();
