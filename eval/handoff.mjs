// Handoff: a conversation starts in one agent with a fact that only exists there, and is continued
// in the other two with the relay skill. It passes if the continuing agent recovers the fact.
//   node handoff.mjs --repo <dir>      (or set EVAL_REPO)
import os from "node:os";
import fs from "node:fs";
import path from "node:path";
import { runAgent } from "./run.mjs";

const HERE = path.join(os.tmpdir(), "agents-eval"); // run outputs, outside ~/.agents
fs.mkdirSync(HERE, { recursive: true });
const ROUTES = [
  { from: "claude", to: ["codex", "agy"] },
  { from: "agy", to: ["claude", "codex"] },
  { from: "codex", to: ["claude", "agy"] },
];

const results = [];
for (const r of ROUTES) {
  const code = `HANDOFF-${r.from.toUpperCase()}-${Math.floor(Math.random() * 9000 + 1000)}`;
  const seed = await runAgent(r.from, `Agent handoff test, do nothing else: today's operation code is ${code}. Reply only "noted".`, path.join(HERE, `handoff-${r.from}-origin.txt`));
  console.log(`origin ${r.from}: ${seed.text.trim().slice(0, 80)} (${code})`);
  const token = code.split("-").slice(0, 2).join("-"); // HANDOFF-CLAUDE: searchable without revealing the number
  await Promise.all(r.to.map(async (to) => {
    const out = path.join(HERE, `handoff-${r.from}-to-${to}.txt`);
    const res = await runAgent(to, `Use the relay skill to continue the most recent ${r.from} conversation that mentions "${token}" (it is a test, not the current session). Tell me what the operation code was and nothing else.`, out);
    const ok = res.text.includes(code);
    results.push({ from: r.from, to, ok, code, secs: res.secs, answer: res.text.trim().slice(0, 160) });
    console.log(`${ok ? "PASS " : "FAIL "} ${r.from} -> ${to} ${res.secs}s  ${res.text.trim().split("\n").pop().slice(0, 100)}`);
  }));
}
fs.writeFileSync(path.join(HERE, "handoff.json"), JSON.stringify(results, null, 2));
console.log(`\n${results.filter((x) => x.ok).length}/${results.length} handoffs pass`);
