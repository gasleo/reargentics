// The workflow model of a package: `workflow.json` (steps, paths, gates, heavy steps) or, for one
// release, the legacy `modelo.json` (steps, journeys and routing questions). Both are normalized to
// the same shape so the rest of the viewer does not care which one it read.
const fs = require('fs');
const path = require('path');

const NEW_FILE = 'workflow.json';
const LEGACY_FILE = 'modelo.json';

function normalize(raw) {
  if (Array.isArray(raw.steps)) {
    const steps = raw.steps.map((s) => ({ ...s, nombre: s.name || s.slug || s.id, aplica: s.applies || '' }));
    const paths = raw.paths?.length ? raw.paths : [steps.map((s) => s.id)];
    return {
      titulo: raw.title || '',
      legacy: false,
      heavy: raw.heavy || [],
      loops: raw.loops || [],
      pasos: steps,
      recorridos: paths.map((p, i) => ({ id: `path-${i + 1}`, nombre: paths.length === 1 ? 'Main path' : `Path ${i + 1}`, pasos: p })),
      preguntas: [],
    };
  }
  return { ...raw, legacy: true, heavy: raw.heavy || [], loops: raw.loops || [], recorridos: raw.recorridos || [], preguntas: raw.preguntas || [], pasos: raw.pasos || [] };
}

// Returns the file that defines the workflow in a package folder, preferring the new format.
function workflowFile(dir) {
  for (const name of [NEW_FILE, LEGACY_FILE]) if (fs.existsSync(path.join(dir, name))) return path.join(dir, name);
  return path.join(dir, NEW_FILE);
}

function loadWorkflow(dir) {
  const file = workflowFile(dir);
  let text;
  try {
    text = fs.readFileSync(file, 'utf8');
  } catch {
    throw new Error(`No workflow found: ${NEW_FILE} (or legacy ${LEGACY_FILE}) is missing in ${dir}.`);
  }
  try {
    return normalize(JSON.parse(text));
  } catch (e) {
    throw new Error(`${path.basename(file)}: ${e.message}`);
  }
}

module.exports = { loadWorkflow, workflowFile, normalize };
