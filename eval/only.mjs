// Runs only the given case on the given agents:  node only.mjs --repo <dir> memory claude codex agy
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { PROBES, runAgent } from "./run.mjs";
const HERE = path.join(os.tmpdir(), "agents-eval"); // run outputs, outside ~/.agents
fs.mkdirSync(HERE, { recursive: true });
const rest = process.argv.slice(2).filter((a, i, all) => a !== "--repo" && all[i - 1] !== "--repo");
const [id, ...agents] = rest;
const p = PROBES.find((x) => x.id === id);
if (!p) { console.error(`Unknown case: ${id}. Available: ${PROBES.map((x) => x.id).join(", ")}`); process.exit(1); }
await Promise.all(agents.map(async (a) => {
  const r = await runAgent(a, p.prompt, path.join(HERE, `${a}-${p.id}.txt`));
  console.log(`${p.check(r.text) ? "PASS " : "FAIL "} ${a} ${p.id} ${r.secs}s  ${r.text.trim().split("\n")[0].slice(0, 140)}`);
}));
