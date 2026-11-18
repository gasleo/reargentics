// Pure helpers of the Worker panel (no DOM): loaded by ticket.html before ticket.js and required by the tests.
const WORKER_MAX_EVENTS = 300;
const OUTPUT_HEAD = 3;
const OUTPUT_TAIL = 3;

// The answer starts at `--since` or at the first event that was still running, so it always ends at `total`:
// its first index is total - events.length. It replaces everything from there on; the rest is kept.
function mergeEvents(prev, res) {
  const start = Math.max(0, Math.min(res.total - res.events.length, prev.length));
  return prev.slice(0, start).concat(res.events);
}

// Output of a tool: whole when short, else its first and last lines unless `abierto`.
function recortarSalida(output, abierto) {
  const lines = String(output).split('\n');
  if (abierto || lines.length <= OUTPUT_HEAD + OUTPUT_TAIL) return { text: lines.join('\n'), lines: lines.length, recortado: false };
  return { text: [...lines.slice(0, OUTPUT_HEAD), `… ${lines.length - OUTPUT_HEAD - OUTPUT_TAIL} more lines …`, ...lines.slice(-OUTPUT_TAIL)].join('\n'), lines: lines.length, recortado: true };
}

if (typeof module !== 'undefined') module.exports = { mergeEvents, recortarSalida, WORKER_MAX_EVENTS };
