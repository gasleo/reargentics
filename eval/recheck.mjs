// Re-evaluates the saved outputs with the current checks (without running the agents again).
import os from "node:os";
import fs from "node:fs";
import path from "node:path";
import { PROBES } from "./run.mjs";
const HERE = path.join(os.tmpdir(), "agents-eval"); // run outputs, outside ~/.agents
fs.mkdirSync(HERE, { recursive: true });
let ok = 0, n = 0;
for (const agent of ["claude", "codex", "agy"]) for (const p of PROBES) {
  const f = path.join(HERE, `${agent}-${p.id}.txt`);
  if (!fs.existsSync(f)) continue;
  n++;
  const pass = p.check(fs.readFileSync(f, "utf8"));
  if (pass) ok++;
  else console.log(`FAIL ${agent} ${p.id}`);
}
console.log(`${ok}/${n} pass`);
