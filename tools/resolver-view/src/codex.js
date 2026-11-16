const fs = require('fs');
const os = require('os');
const path = require('path');
const cache = new Map();

function codexSessions(key, root = path.join(os.homedir(), '.codex', 'sessions')) {
  const sessions = [];
  if (!fs.existsSync(root)) return sessions;
  // The ticket key is embedded in worktree names, e.g. ABC-123-08-exec.
  const years = fs.readdirSync(root).filter((s) => /^\d{4}$/.test(s));
  for (const year of years) for (const month of fs.readdirSync(path.join(root, year))) {
    const monthDir = path.join(root, year, month);
    if (!fs.statSync(monthDir).isDirectory()) continue;
    for (const day of fs.readdirSync(monthDir)) {
      const dayDir = path.join(monthDir, day);
      if (!fs.statSync(dayDir).isDirectory()) continue;
      for (const file of fs.readdirSync(dayDir).filter((s) => s.endsWith('.jsonl'))) {
        const full = path.join(dayDir, file);
        const stat = fs.statSync(full);
        const cached = cache.get(`${full}|${key}`);
        if (cached && cached.mtimeMs === stat.mtimeMs && cached.size === stat.size) {
          if (cached.agent?.ticket === key) sessions.push(cached.agent.value);
          continue;
        }
        const lines = fs.readFileSync(full, 'utf8').split('\n');
        let meta;
        try { meta = JSON.parse(lines[0]).payload; } catch { continue; }
        const cwd = meta?.cwd || '';
        if (!new RegExp(`(?:^|[/\\\\])${key}(?:-([0-9]{2}[a-z]?))?(?:-|[/\\\\]|$)`, 'i').test(cwd)) { cache.set(`${full}|${key}`, { mtimeMs: stat.mtimeMs, size: stat.size, agent: null }); continue; }
        const step = new RegExp(`${key}-(\\d{2}[a-z]?)(?:-|$)`, 'i').exec(path.basename(cwd))?.[1] || null;
        let model = null, usage = null, end = null;
        for (const line of lines.slice(1)) {
          let event;
          try { event = JSON.parse(line); } catch { continue; }
          if (event.type === 'turn_context') model = event.payload?.model || model;
          if (event.type === 'event_msg' && event.payload?.type === 'token_count') usage = event.payload.info?.total_token_usage || usage;
          if (event.type === 'event_msg' && event.payload?.type === 'task_complete') end = event.timestamp;
        }
        const agent = { id: /([0-9a-f]{8}-[0-9a-f-]{27,})\.jsonl$/i.exec(file)?.[1] || meta.session_id || meta.id, tipo: 'Codex', nombre: 'Codex', proveedor: 'codex', modelo: model, paso: step, inicio: meta.timestamp, fin: end, enCurso: !end, corridas: 1, duracionMs: end ? Math.max(0, Date.parse(end) - Date.parse(meta.timestamp)) : null, tokens: usage ? { input: Math.max(0, (usage.input_tokens || 0) - (usage.cached_input_tokens || 0)), output: usage.output_tokens || 0, cache_read: usage.cached_input_tokens || 0, cache_write: 0 } : null };
        cache.set(`${full}|${key}`, { mtimeMs: stat.mtimeMs, size: stat.size, agent: { ticket: key, value: agent } });
        sessions.push(agent);
      }
    }
  }
  return sessions;
}

// Adds Codex sessions (no journal events of their own) to the projected journal.
function sumarCodex(journal, sessions) {
  if (!journal || journal.vacio) return journal;
  for (const a of sessions) {
    if (journal.agentes.some((existing) => existing.id === a.id)) continue;
    journal.agentes.push(a);
    journal.agentesEnCurso += Number(a.enCurso);
    const grupo = (journal.porModelo[a.modelo || 'no data'] ||= { agentes: 0, tokens: { input: 0, output: 0, cache_read: 0, cache_write: 0 } });
    grupo.agentes++;
    if (!a.tokens) grupo.sinConsumo = (grupo.sinConsumo || 0) + 1;
    for (const k of Object.keys(journal.tokens)) {
      journal.tokens[k] += a.tokens?.[k] || 0;
      grupo.tokens[k] += a.tokens?.[k] || 0;
    }
    if (a.paso && journal.pasos[a.paso]) {
      journal.pasos[a.paso].agentes++;
      for (const k of Object.keys(journal.tokens)) journal.pasos[a.paso].tokens[k] += a.tokens?.[k] || 0;
    }
    journal.linea.marcas.push(a.inicio);
    if (a.fin) journal.linea.marcas.push(a.fin);
  }
  journal.linea.marcas.sort();
  return journal;
}

module.exports = { codexSessions, sumarCodex };

