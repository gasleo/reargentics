const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { readTicket, ticketState, listTickets } = require('../src/ticket');
const { normalize, loadWorkflow } = require('../src/workflow');

// Legacy model (modelo.json): steps, journeys and routing questions.
const legacy = normalize({
  titulo: 't',
  pasos: [
    { id: '00', nombre: 'Intake', aplica: 'Always' },
    { id: '03', nombre: 'Leveling', aplica: 'Before the PRD' },
    { id: '04', nombre: 'Impact', aplica: 'T3' },
    { id: '07', nombre: 'Slideshow', aplica: 'T6' },
    { id: '08', nombre: 'Implement', aplica: 'If there is code' },
    { id: '09', nombre: 'Data', aplica: 'T4' },
  ],
  recorridos: [
    { id: 'bug', nombre: 'Bug', pasos: ['00', '01', '03'] },
    { id: 'feature', nombre: 'Feature', pasos: ['00', '03', '04?', '07?', '08'] },
  ],
  preguntas: [
    { id: 'T1', paso: '00', texto: 'Type', valores: ['FEATURE', 'BUG'], tipo: 'ruteo', umbral: 0.85 },
    { id: 'T3', paso: '00', texto: 'Contract', valores: ['SI', 'NO'], tipo: 'ruteo', decide: 'SÍ activa 04', conservador: 'SI', umbral: 0.85 },
    { id: 'T6', paso: '00', texto: 'Audience', valores: ['SI', 'NO'], tipo: 'ruteo', decide: 'SÍ activa 07', umbral: 0.7 },
    { id: 'N2', paso: '03', texto: 'Leveled', valores: ['SI', 'NO', 'IND'], tipo: 'verificacion', esperado: 'SI' },
  ],
});

function backlog(files) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'rv-backlog-'));
  for (const [rel, content] of Object.entries(files)) {
    const file = path.join(root, rel);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, typeof content === 'string' ? content : JSON.stringify(content));
  }
  return root;
}

// Contracts with the legacy Spanish keys, as written before the rename.
const intake = {
  paso: '00-intake',
  ticket: 'ABC-1',
  respuestas: { T1: { valor: 'FEATURE', confianza: 0.97 }, T3: { valor: 'SI', confianza: 0.7, resuelto: 'conservador', confirmado_por: 'usuario' }, T6: { valor: 'NO', confianza: 0.8 } },
  confianza_global: 0.77,
  artefacto: { pasos: ['03', '04', '08'] },
};

test('orders the steps by the T1 path and explains what is in and what is out (legacy contracts)', () => {
  const root = backlog({ 'ABC-1/flujo/00-intake.json': intake });
  const s = ticketState(legacy, 'ABC-1', readTicket(root, 'ABC-1'));
  assert.strictEqual(s.recorrido.id, 'feature');
  assert.deepStrictEqual(s.pasos.map((p) => [p.id, p.estado]), [['00', 'completo'], ['03', 'siguiente'], ['04', 'pendiente'], ['07', 'no-aplica'], ['08', 'pendiente']]);
  assert.strictEqual(s.actual, '03');
  assert.deepStrictEqual(s.progreso, { hechos: 1, total: 4 });
  assert.match(s.pasos.find((p) => p.id === '04').motivo, /T3 = SI \(conservative, confirmed by the user\)/);
  assert.strictEqual(s.pasos.find((p) => p.id === '07').motivo, 'T6 = NO');
  assert.ok(s.avisos.some((a) => /confirmado_por/.test(a.texto)));
});

test('added steps add steps and a pending merge leaves the step waiting for OK (legacy keys and values)', () => {
  const root = backlog({
    'ABC-1/flujo/00-intake.json': intake,
    'ABC-1/flujo/03-leveling.json': {
      paso: '03-leveling',
      ticket: 'ABC-1',
      entidades: [{ id: 'repo-a', respuestas: { N2: { valor: 'NO', origen: 'deterministica' } }, confianza: 0.9, acciones: { 'merge a → b': 'pendiente-ok' }, artefacto: {} }],
      pasos_agregados: ['09'],
      artefacto: { resultado: 'esperando-ok' },
    },
  });
  const s = ticketState(legacy, 'ABC-1', readTicket(root, 'ABC-1'));
  assert.strictEqual(s.pasos.find((p) => p.id === '03').estado, 'esperando');
  assert.strictEqual(s.pasos.find((p) => p.id === '09').motivo, 'Added by 03');
  assert.deepStrictEqual(s.acciones.map((a) => [a.entidad, a.estado]), [['repo-a', 'pending-ok']]);
  assert.deepStrictEqual(s.contratos['03'].alertas, ['repo-a: N2 = NO, expected SI']);
});

test('pending-user does not leave the step waiting and a step with alerts does not stop the routing', () => {
  const root = backlog({
    'ABC-1/flujo/00-intake.json': intake,
    'ABC-1/flujo/03-leveling.json': {
      paso: '03-leveling',
      ticket: 'ABC-1',
      entidades: [{ id: 'repo-a', respuestas: { N2: { valor: 'NO', origen: 'deterministica' } }, confianza: 0.9, acciones: { rebase: 'pendiente-usuario' }, artefacto: {} }],
    },
    'ABC-1/flujo/04-impact.json': { paso: '04-impact', ticket: 'ABC-1', acciones: { 'gateway-request': 'pendiente-usuario' }, confianza_global: 0.9 },
  });
  const s = ticketState(legacy, 'ABC-1', readTicket(root, 'ABC-1'));
  assert.deepStrictEqual(s.pasos.filter((p) => p.aplica).map((p) => [p.id, p.estado]), [['00', 'completo'], ['03', 'atencion'], ['04', 'completo'], ['08', 'siguiente']]);
  assert.strictEqual(s.actual, '08');
  assert.deepStrictEqual(s.progreso, { hechos: 3, total: 4 });
});

test('a step with a letter (11b) is not confused with the one of its digits', () => {
  const m = normalize({ ...legacy, pasos: [...legacy.pasos, { id: '11', nombre: 'Security' }, { id: '11b', nombre: 'Local QA' }], recorridos: [{ id: 'feature', nombre: 'F', pasos: ['00', '11?', '11b'] }] });
  const root = backlog({
    'ABC-3/flujo/00-intake.json': { ...intake, ticket: 'ABC-3', artefacto: { pasos: ['11', '11b'] } },
    'ABC-3/flujo/11b-local-qa.json': { paso: '11b-local-qa', ticket: 'ABC-3', confianza_global: 0.9 },
    'ABC-3/flujo/historial/11b-local-qa.1.json': { paso: '11b-local-qa', ticket: 'ABC-3' },
  });
  const s = ticketState(m, 'ABC-3', readTicket(root, 'ABC-3'));
  assert.deepStrictEqual(s.pasos.map((p) => [p.id, p.estado]), [['00', 'completo'], ['11', 'siguiente'], ['11b', 'completo']]);
  assert.deepStrictEqual(Object.keys(s.historial), ['11b']);
});

test('without intake everything is pending and a broken JSON is reported without breaking', () => {
  const root = backlog({ 'ABC-2/resolver/03-x.json': '{ broken' });
  const s = ticketState(legacy, 'ABC-2', readTicket(root, 'ABC-2'));
  assert.strictEqual(s.actual, '00');
  assert.match(s.avisos[0].texto, /Invalid JSON/);
  assert.deepStrictEqual(listTickets(root).map((t) => t.key), ['ABC-2']);
});

test('rejects keys that are not tickets', () => {
  assert.throws(() => readTicket(os.tmpdir(), '../etc'), /Invalid ticket/);
});

// ---- new format: workflow.json + English contracts in resolver/ ----

const workflow = normalize({
  title: 'Resolving a requirement',
  steps: [
    { id: '00', slug: 'intake', name: 'Intake', applies: 'always' },
    { id: '06', slug: 'prd', name: 'PRD', applies: 'behavior change', gates: ['prd'] },
    { id: '08', slug: 'implement', name: 'Implement', applies: 'code', heavy: true },
    { id: '12', slug: 'pr', name: 'Pull request', applies: 'always' },
  ],
  paths: [['00', '06', '08', '12'], ['00', '08', '12']],
  heavy: ['08'],
});

test('workflow.json: steps, paths and heavy steps are normalized', () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'rv-wf-'));
  fs.writeFileSync(path.join(dir, 'workflow.json'), JSON.stringify({ title: 'W', steps: [{ id: '00', slug: 'intake', name: 'Intake', applies: 'always' }], paths: [['00']], heavy: [] }));
  const m = loadWorkflow(dir);
  assert.strictEqual(m.titulo, 'W');
  assert.strictEqual(m.legacy, false);
  assert.deepStrictEqual(m.recorridos.map((r) => [r.id, r.pasos]), [['path-1', ['00']]]);
  assert.strictEqual(m.pasos[0].nombre, 'Intake');
  assert.throws(() => loadWorkflow(path.join(dir, 'nope')), /No workflow found/);
});

test('modelo.json is still read when workflow.json is absent', () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'rv-wf-'));
  fs.writeFileSync(path.join(dir, 'modelo.json'), JSON.stringify({ titulo: 'Old', pasos: [{ id: '00', nombre: 'Intake' }], recorridos: [{ id: 'feature', nombre: 'F', pasos: ['00'] }], preguntas: [] }));
  const m = loadWorkflow(dir);
  assert.strictEqual(m.legacy, true);
  assert.strictEqual(m.titulo, 'Old');
});

test('English contracts in resolver/: the intake names the path and actions use the new values', () => {
  const root = backlog({
    'ABC-5/resolver/00-intake.json': { step: '00-intake', ticket: 'ABC-5', answers: { kind: { value: 'feature', confidence: 0.9, origin: 'classified' } }, global_confidence: 0.9, artifact: { path: 'path-2', steps: ['08', '12'] } },
    'ABC-5/resolver/08-implement.json': { step: '08-implement', ticket: 'ABC-5', actions: { push: 'pending-ok', 'notify-qa': 'pending-user' }, global_confidence: 0.9, artifact: { result: 'waiting-ok' } },
  });
  const s = ticketState(workflow, 'ABC-5', readTicket(root, 'ABC-5'));
  assert.strictEqual(s.recorrido.id, 'path-2');
  assert.deepStrictEqual(s.pasos.map((p) => [p.id, p.estado]), [['00', 'completo'], ['08', 'esperando'], ['12', 'pendiente']]);
  assert.deepStrictEqual(s.acciones.map((a) => [a.nombre, a.estado]), [['push', 'pending-ok'], ['notify-qa', 'pending-user']]);
  assert.deepStrictEqual(s.avisos, []);
  assert.strictEqual(s.pasos.find((p) => p.id === '08').pesado, true);
});

test('journaled actions update the contract: a step waiting on an action stops waiting once it is done or discarded', () => {
  const root = backlog({
    'ABC-11/resolver/00-intake.json': { step: '00-intake', ticket: 'ABC-11', actions: { 'create-branch': 'pending-ok' }, global_confidence: 0.9, artifact: { path: 'path-2', steps: ['08', '12'] } },
    'ABC-11/resolver/08-implement.json': { step: '08-implement', ticket: 'ABC-11', entities: [{ id: 'svc', actions: { merge: 'pending-ok' } }], actions: { push: 'pending-ok' }, global_confidence: 0.9, artifact: { result: 'waiting-ok' } },
  });
  const files = readTicket(root, 'ABC-11');
  assert.deepStrictEqual(ticketState(workflow, 'ABC-11', files).pasos.map((p) => p.estado), ['esperando', 'esperando', 'pendiente']);

  const journal = { acciones: [
    { nombre: 'create-branch', paso: null, estado: 'done', desde: 't1' }, // emitted without --step
    { nombre: 'push', paso: '08', estado: 'discarded', desde: 't2' },
    { nombre: 'merge', paso: '08', estado: 'pending-ok', desde: 't3' }, // pending in the journal does not change anything
  ] };
  let s = ticketState(workflow, 'ABC-11', files, journal);
  assert.deepStrictEqual(s.acciones.map((a) => [a.paso, a.nombre, a.estado]), [['00', 'create-branch', 'done'], ['08', 'push', 'discarded'], ['08', 'merge', 'pending-ok']]);
  assert.deepStrictEqual(s.pasos.map((p) => p.estado), ['completo', 'esperando', 'pendiente']);

  journal.acciones.push({ nombre: 'merge', paso: '08', estado: 'ok', desde: 't4' });
  journal.acciones.splice(2, 1);
  s = ticketState(workflow, 'ABC-11', files, journal);
  assert.deepStrictEqual(s.pasos.map((p) => p.estado), ['completo', 'completo', 'siguiente']);
  // another step's action with the same name is not touched
  assert.strictEqual(ticketState(workflow, 'ABC-11', files, { acciones: [{ nombre: 'push', paso: '12', estado: 'done' }] }).pasos[1].estado, 'esperando');
});

test('a new-format intake without a step list activates every step of the first path', () => {
  const root = backlog({ 'ABC-6/resolver/00-intake.json': { step: '00-intake', ticket: 'ABC-6', global_confidence: 0.9 } });
  const s = ticketState(workflow, 'ABC-6', readTicket(root, 'ABC-6'));
  assert.deepStrictEqual(s.pasos.map((p) => p.id), ['00', '06', '08', '12']);
  assert.strictEqual(s.actual, '06');
});

test('the legacy flujo/ folder is read only when resolver/ does not exist', () => {
  const both = backlog({ 'ABC-7/resolver/00-intake.json': { step: '00-intake', ticket: 'ABC-7' }, 'ABC-7/flujo/00-intake.json': '{ ignored' });
  const t = readTicket(both, 'ABC-7');
  assert.strictEqual(t.contratos.length, 1);
  assert.ok(t.contratos[0].contrato);
  assert.ok(t.dir.endsWith('resolver'));
  const old = backlog({ 'ABC-8/flujo/00-intake.json': intake });
  assert.ok(readTicket(old, 'ABC-8').dir.endsWith('flujo'));
  assert.throws(() => readTicket(backlog({ 'ABC-9/PRD.md': 'x' }), 'ABC-9'), /ABC-9 has no contracts/);
});

test('the history folder is read from history/ and, for old tickets, historial/', () => {
  const root = backlog({
    'ABC-10/resolver/00-intake.json': { step: '00-intake', ticket: 'ABC-10' },
    'ABC-10/resolver/history/00-intake.1.json': { step: '00-intake', ticket: 'ABC-10' },
  });
  assert.deepStrictEqual(readTicket(root, 'ABC-10').historial.map((h) => h.archivo), ['00-intake.1.json']);
});
