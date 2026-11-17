const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { readJournal, proyectarJournal, duracion } = require('../src/journal');

const base = { run: 'r1', ticket: 'ABC-1', session: 's1' };
let minuto = 0;
const ev = (type, extra = {}) => ({ ts: new Date(Date.UTC(2026, 9, 27, 12, minuto++)).toISOString(), ...base, type, source: 'cli', ...extra });

function backlog(lineas) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'rv-journal-'));
  fs.mkdirSync(path.join(root, 'ABC-1', 'resolver'), { recursive: true });
  fs.writeFileSync(path.join(root, 'ABC-1', 'resolver', 'journal.jsonl'), lineas.map((l) => (typeof l === 'string' ? l : JSON.stringify(l))).join('\n') + '\n');
  return root;
}

test('proyecta pasos, agentes, tokens, esperas y errores repetidos', () => {
  minuto = 0;
  const tokens = { input: 10, output: 100, cache_read: 1000, cache_write: 50 };
  const eventos = [
    ev('run.start'),
    ev('step.start', { step: '08' }),
    ev('agent.start', { step: '08', agent: 'a1', source: 'hook', data: { agent_type: 'Explore' } }),
    ev('tool.error', { step: '08', agent: 'a1', data: { tool: 'Bash', fingerprint: 'f1', error: 'boom' } }),
    ev('tool.error', { step: '08', agent: 'a1', data: { tool: 'Bash', fingerprint: 'f1', error: 'boom' } }),
    ev('agent.stop', { step: '08', agent: 'a1', data: { agent_type: 'Explore', model: 'claude-sonnet-5-5', tokens, tool_calls: 7, last_message: 'listo' } }),
    ev('gate.wait', { step: '08', data: { tipo: 'plan-08', pregunta: 'Approve the plan?' } }),
    ev('gate.answer', { step: '08', data: { tipo: 'plan-08', respuesta: 'sí' } }),
    ev('action.pending', { step: '08', data: { nombre: 'push', tipo: 'push' } }),
    ev('step.end', { step: '08', data: { resultado: 'hecho' } }),
    ev('step.reopen', { step: '06', data: { por: '08' } }),
    ev('gate.wait', { step: '06', data: { tipo: 'prd' } }),
    'this is not json',
  ];
  const j = proyectarJournal(readJournal(backlog(eventos), 'ABC-1'), new Date(Date.UTC(2026, 9, 27, 13, 0)).toISOString());

  assert.strictEqual(j.pasoActual, '06');
  assert.strictEqual(j.abierta, true);
  assert.deepStrictEqual(j.pasos['08'], { id: '08', intentos: 1, resultado: 'hecho', agentes: 1, tokens, errores: 2, trabajoMs: 8 * 60000, enCurso: false });
  assert.strictEqual(j.pasos['06'].reabiertoPor, '08');
  assert.strictEqual(j.pasos['06'].enCurso, true);
  assert.deepStrictEqual(j.agentes.map((a) => [a.tipo, a.modelo, a.duracionMs, a.toolCalls]), [['Explore', 'claude-sonnet-5-5', 3 * 60000, 7]]);
  assert.deepStrictEqual(j.porModelo, { 'claude-sonnet-5-5': { agentes: 1, tokens } });
  // plan-08 waited 1 minute; the PRD is open from 12:11 until "now" (13:00).
  assert.strictEqual(j.esperaMs, 60000 + 49 * 60000);
  assert.deepStrictEqual(j.gatesAbiertos.map((g) => g.tipo), ['prd']);
  assert.deepStrictEqual(j.acciones.map((a) => [a.nombre, a.estado]), [['push', 'pending-ok']]);
  assert.strictEqual(j.erroresRepetidos[0].ocurrencias, 2);
  assert.deepStrictEqual(j.alertas, ['Journal line 13 is not JSON', 'Same error 2 times in 08 (Bash) without a checkpoint']);
  assert.deepStrictEqual(j.linea.tramos.map((t) => [t.paso, t.resultado, Boolean(t.abierto)]), [['08', 'hecho', false], ['06', null, true]]);
  assert.strictEqual(j.linea.tramos[1].fin, eventos[11].ts); // an open step reaches the last event
  assert.deepStrictEqual(j.linea.fallas.map((f) => f.repetido), [true, true]);
  assert.strictEqual(j.linea.marcas.length, 12);
});

test('the step launcher pauses the step on its gate.wait and its failure note; gates and actions are matched by id', () => {
  minuto = 0;
  const launcher = { session: 'coord' };
  const worker = { session: 'w1' };
  const run = { runner: 'claude', attempt: 1 };
  const j = proyectarJournal({ eventos: [
    ev('run.start', launcher),
    ev('step.start', { ...launcher, step: '05', data: run }),
    ev('gate.wait', { ...worker, step: '05', data: { gate: 'lib' } }), // the worker's own wait does not end the step
    ev('gate.wait', { ...launcher, step: '05', data: { gate: 'lib', question: 'Which library?' } }),
    ev('gate.answer', { ...launcher, step: '05', data: { gate: 'lib', value: 'exceljs' } }),
    ev('step.start', { ...launcher, step: '05', data: run }),
    ev('note', { ...launcher, step: '05', data: { type: 'step.fail', cause: 'invalid JSON' } }),
    ev('step.start', { ...launcher, step: '06', data: run }),
    ev('step.end', { ...launcher, step: '06', data: { status: 'done' } }),
    ev('action.done', { ...launcher, step: '00', data: { name: 'create-branch' } }),
    ev('action.discard', { ...launcher, data: { action: 'merge' } }), // legacy key, no step
  ], invalidas: [] });

  assert.deepStrictEqual(j.alertas, []);
  assert.deepStrictEqual([j.pasos['05'].enCurso, j.pasos['05'].resultado, j.pasos['05'].trabajoMs], [false, 'fail', 2 * 60000 + 60000]);
  assert.strictEqual(j.pasoActual, null);
  assert.deepStrictEqual(j.gates.map((g) => [g.gate, g.pregunta, g.respuesta]), [['lib', 'Which library?', 'exceljs']]);
  assert.deepStrictEqual(j.gatesAbiertos, []);
  assert.deepStrictEqual(j.acciones.map((a) => [a.paso, a.nombre, a.estado]), [['00', 'create-branch', 'done'], [null, 'merge', 'discarded']]);
});

test('el checkpoint de mismo error apaga la alerta y la sesión cerrada cierra agentes colgados', () => {
  minuto = 0;
  const j = proyectarJournal(
    readJournal(
      backlog([
        ev('run.start'),
        ev('step.start', { step: '01' }),
        ev('tool.error', { step: '01', data: { tool: 'Bash', fingerprint: 'f', error: 'x' } }),
        ev('tool.error', { step: '01', data: { tool: 'Bash', fingerprint: 'f', error: 'x' } }),
        ev('checkpoint', { step: '01', data: { momento: 'mismo-error', veredicto: 'replantear' } }),
        ev('agent.start', { step: '01', agent: 'a2', data: { agent_type: 'qa-web' } }),
        ev('session.end'),
        ev('run.resume', { session: 's2' }),
        ev('run.end', { session: 's2' }),
      ]),
      'ABC-1',
    ),
  );
  assert.strictEqual(j.erroresRepetidos[0].checkpoint, true);
  assert.deepStrictEqual(j.alertas, ['Agent qa-web was left open when the session ended']);
  assert.strictEqual(j.agentesEnCurso, 0);
  assert.strictEqual(j.sesiones.length, 2);
  assert.strictEqual(j.abierta, false);
  assert.strictEqual(j.pasoActual, null);
});

test('un paso que arranca sin step.end del anterior lo cierra como interrumpido', () => {
  minuto = 0;
  const j = proyectarJournal(readJournal(backlog([ev('run.start'), ev('step.start', { step: '08' }), ev('step.reopen', { step: '06', data: { por: '08' } })]), 'ABC-1'));
  assert.deepStrictEqual(j.linea.tramos.map((t) => [t.paso, t.resultado, Boolean(t.abierto)]), [['08', 'interrumpido', false], ['06', null, true]]);
  assert.strictEqual(j.pasos['08'].trabajoMs, 60000);
  assert.match(j.alertas[0], /06 started without a step.end for 08/);
});

test('sin journal devuelve null y las keys inválidas se rechazan', () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'rv-journal-'));
  assert.strictEqual(readJournal(root, 'ABC-9'), null);
  assert.throws(() => readJournal(root, '../x'), /Invalid ticket/);
  assert.strictEqual(duracion(90 * 60000), '1h 30m');
});

test('merges diagnostics from <data>/<profile>/diagnostics/<run>.jsonl by run id', () => {
  minuto = 0;
  const root = backlog([ev('run.start'), ev('step.start', { step: '08' }), ev('step.end', { step: '08', data: { resultado: 'hecho' } })]);
  const data = fs.mkdtempSync(path.join(os.tmpdir(), 'rv-data-'));
  fs.mkdirSync(path.join(data, 'acme', 'diagnostics'), { recursive: true });
  const diag = [
    { ts: new Date(Date.UTC(2026, 9, 27, 12, 1, 30)).toISOString(), ...base, type: 'agent.start', agent: 'a1', source: 'hook', data: { agent_type: 'Explore' } },
    { ts: new Date(Date.UTC(2026, 9, 27, 12, 1, 40)).toISOString(), ...base, type: 'agent.stop', agent: 'a1', source: 'hook', data: { agent_type: 'Explore', model: 'claude-sonnet-5-5', tokens: { output: 5 } } },
  ];
  fs.writeFileSync(path.join(data, 'acme', 'diagnostics', 'r1.jsonl'), diag.map((e) => JSON.stringify(e)).join('\n') + '\n');
  fs.writeFileSync(path.join(data, 'acme', 'diagnostics', 'other-run.jsonl'), JSON.stringify({ ...diag[0], run: 'other-run', agent: 'zz' }) + '\n');
  const j = proyectarJournal(readJournal(root, 'ABC-1', { data, profile: 'acme' }));
  assert.strictEqual(j.agentes.length, 1);
  assert.strictEqual(j.pasos['08'].agentes, 1);
  assert.strictEqual(j.agentes[0].modelo, 'claude-sonnet-5-5');
  // without the diagnostics location only the flow events are read
  assert.strictEqual(proyectarJournal(readJournal(root, 'ABC-1')).agentes.length, 0);
});

test('a legacy journal with everything in one file does not count events twice', () => {
  minuto = 0;
  const eventos = [ev('run.start'), ev('step.start', { step: '08' }), ev('agent.start', { step: '08', agent: 'a1', source: 'hook', data: { agent_type: 'Explore' } })];
  const root = backlog(eventos);
  const data = fs.mkdtempSync(path.join(os.tmpdir(), 'rv-data-'));
  fs.mkdirSync(path.join(data, 'acme', 'diagnostics'), { recursive: true });
  fs.writeFileSync(path.join(data, 'acme', 'diagnostics', 'r1.jsonl'), JSON.stringify(eventos[2]) + '\n');
  const j = proyectarJournal(readJournal(root, 'ABC-1', { data, profile: 'acme' }));
  assert.strictEqual(j.agentes[0].corridas, 1);
});

test('event payloads in English and in the legacy Spanish keys are both read', () => {
  minuto = 0;
  const j = proyectarJournal({ eventos: [
    ev('step.start', { step: '04' }),
    ev('gate.wait', { step: '04', data: { type: 'prd', question: 'Approve?' } }),
    ev('gate.answer', { step: '04', data: { type: 'prd', answer: 'yes' } }),
    ev('gate.wait', { step: '04', data: { tipo: 'plan', pregunta: 'Plan?' } }),
    ev('action.pending', { step: '04', data: { name: 'push' } }),
    ev('action.pending', { step: '04', data: { nombre: 'merge' } }),
    ev('step.end', { step: '04', data: { result: 'waiting-user' } }),
  ], invalidas: [] });
  assert.deepStrictEqual(j.gates.map((g) => [g.tipo, g.pregunta, g.respuesta]), [['prd', 'Approve?', 'yes'], ['plan', 'Plan?', null]]);
  assert.deepStrictEqual(j.acciones.map((a) => [a.nombre, a.estado]), [['push', 'pending-ok'], ['merge', 'pending-ok']]);
  assert.strictEqual(j.pasos['04'].resultado, 'waiting-user');
});

test('Codex conserva metadatos de inicio y hereda el paso de su sesión', () => {
  const eventos = [
    ev('step.start', { step: '11b' }),
    ev('agent.start', { agent: 'codex-1', data: { agent_type: 'reviewer', provider: 'codex', model: 'gpt-6', name: 'Review' } }),
    ev('step.end', { step: null }),
    ev('agent.stop', { agent: 'codex-1', step: 'null', data: { tokens: { output: 20 } } }),
  ];
  const j = proyectarJournal({ eventos, invalidas: [] });
  assert.deepStrictEqual(Object.keys(j.pasos), ['11b']);
  assert.strictEqual(j.pasos['11b'].agentes, 1);
  assert.strictEqual(j.agentes[0].proveedor, 'codex');
  assert.strictEqual(j.agentes[0].modelo, 'gpt-6');
  assert.strictEqual(j.agentes[0].nombre, 'Review');
  assert.strictEqual(j.agentes[0].paso, '11b');
});

test('un step null no crea un paso ni roba actividad de otra sesión', () => {
  const j = proyectarJournal({ eventos: [
    ev('step.start', { step: '08' }),
    ev('step.start', { session: 's2', step: 'null' }),
    ev('agent.start', { session: 's2', agent: 'externo', data: { agent_type: 'codex' } }),
  ], invalidas: [] });
  assert.deepStrictEqual(Object.keys(j.pasos), ['08']);
  assert.strictEqual(j.agentes[0].paso, null);
  assert.strictEqual(j.pasoActual, '08');
  assert.strictEqual(j.alertas.length, 1);
});


test('no confunde salida de git con error ni fallas de agentes distintos con reintentos', () => {
  const eventos = [
    ev('step.start', { step: '08' }),
    ev('tool.error', { step: '08', agent: 'a1', data: { tool: 'Bash', fingerprint: 'status', error: '?? tsconfig.tsbuildinfo' } }),
    ev('tool.error', { step: '08', agent: 'a1', data: { tool: 'Bash', fingerprint: 'quote', error: "unexpected EOF while looking for matching quote" } }),
    ev('tool.error', { step: '08', agent: 'a2', data: { tool: 'Bash', fingerprint: 'quote', error: "unexpected EOF while looking for matching quote" } }),
  ];
  const j = proyectarJournal({ eventos, invalidas: [] });
  assert.strictEqual(j.pasos['08'].errores, 2);
  assert.deepStrictEqual(j.erroresRepetidos, []);
  assert.ok(!j.alertas.some((a) => a.includes('Mismo error')));
});

test('agentes sin cierre informan consumo faltante sin inventar ceros', () => {
  const j = proyectarJournal({ eventos: [
    ev('agent.start', { agent: 'a1', source: 'hook', data: { agent_type: 'general-purpose' } }),
    ev('session.end'),
  ], invalidas: [] });
  assert.strictEqual(j.agentes[0].proveedor, 'claude');
  assert.deepStrictEqual(j.porModelo['no data'], { agentes: 1, tokens: { input: 0, output: 0, cache_read: 0, cache_write: 0 }, sinConsumo: 1 });
});
