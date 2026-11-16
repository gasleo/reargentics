const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { codexSessions, sumarCodex } = require('../src/codex');

test('adds Codex sessions of the ticket worktree to the step and the summary', () => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'rv-codex-'));
  try {
    const dir = path.join(root, '2026', '11', '03');
    fs.mkdirSync(dir, { recursive: true });
    fs.writeFileSync(path.join(dir, 'rollout-2026-11-03T00-00-00-aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee.jsonl'), [
      { type: 'session_meta', payload: { cwd: 'C:\\worktrees\\ABC-123-08-exec', timestamp: '2026-11-03T00:00:00Z' } },
      { type: 'turn_context', payload: { model: 'gpt-6.1-sol' } },
      { type: 'event_msg', payload: { type: 'token_count', info: { total_token_usage: { input_tokens: 20, cached_input_tokens: 12, output_tokens: 5 } } } },
      { type: 'event_msg', timestamp: '2026-11-03T00:01:00Z', payload: { type: 'task_complete' } },
    ].map(JSON.stringify).join('\n'));
    const sessions = codexSessions('ABC-123', root);
    assert.equal(sessions.length, 1);
    assert.equal(sessions[0].paso, '08');
    assert.deepEqual(sessions[0].tokens, { input: 8, output: 5, cache_read: 12, cache_write: 0 });
    const zero = { input: 0, output: 0, cache_read: 0, cache_write: 0 };
    const j = { agentes: [], agentesEnCurso: 0, porModelo: {}, pasos: { '08': { agentes: 0, tokens: { ...zero } } }, tokens: { ...zero }, linea: { marcas: [] } };
    sumarCodex(j, sessions);
    assert.equal(j.pasos['08'].agentes, 1);
    assert.equal(j.porModelo['gpt-6.1-sol'].agentes, 1);
  } finally { fs.rmSync(root, { recursive: true, force: true }); }
});
