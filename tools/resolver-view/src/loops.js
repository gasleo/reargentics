// The build loop as the engine keeps it: <ticket>/resolver/loop-<id>.json, one file per loop.
// Read only, like the rest of the viewer.
const fs = require('fs');
const path = require('path');

const FILE = /^loop-.+\.json$/;
const MAX_BLOCKERS = 5;
const findingNumber = (f) => Number(String(f.id).replace(/\D/g, '')) || 0;

function readLoops(dir) {
  return fs
    .readdirSync(dir)
    .filter((f) => FILE.test(f))
    .sort()
    .flatMap((f) => {
      try {
        return [JSON.parse(fs.readFileSync(path.join(dir, f), 'utf8'))];
      } catch {
        return [];
      }
    });
}

// The blockers are the ones the engine counts: open, addressed or disputed (not yet closed).
function projectLoop(raw) {
  const last = [...(raw.history || [])].reverse().find((h) => h.checks?.length);
  return {
    id: raw.loop,
    iteracion: raw.iteration,
    maximo: raw.max_iterations,
    fase: raw.phase,
    checks: (last?.checks || []).map((c) => ({ id: c.id, status: c.status })),
    bloqueantes: (raw.findings || [])
      .filter((f) => f.severity === 'blocker' && ['open', 'addressed', 'disputed'].includes(f.status))
      .sort((a, b) => findingNumber(a) - findingNumber(b))
      .map((f) => ({ id: f.id, issue: f.issue })),
    escalacion: raw.escalation || null,
  };
}

const loopTitle = (l) => `loop ${l.id} · iteration ${l.iteracion}/${l.maximo} · phase ${l.fase}`;

// Lines of the `status` block for one projected loop.
function loopLines(l) {
  const lines = [loopTitle(l)];
  if (l.checks.length) lines.push(`  checks: ${l.checks.map((c) => `${c.id} ${c.status}`).join(', ')}`);
  if (l.bloqueantes.length) {
    lines.push('  open blockers:');
    for (const b of l.bloqueantes.slice(0, MAX_BLOCKERS)) lines.push(`    ${b.id} ${b.issue.replace(/\s+/g, ' ').slice(0, 70)}`);
    if (l.bloqueantes.length > MAX_BLOCKERS) lines.push(`    … ${l.bloqueantes.length - MAX_BLOCKERS} more`);
  }
  if (l.escalacion) lines.push(`  escalation: ${l.escalacion}`);
  return lines;
}

module.exports = { readLoops, projectLoop, loopLines, loopTitle, FILE };
