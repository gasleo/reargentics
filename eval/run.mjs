// Parity battery: the same prompts, in a fresh session of each agent, standing in the repo.
// Each case has an automatic check against the rule it verifies. Cases come from the core
// (eval/cases.mjs) plus every active profile's ~/.reargentics/profiles/<id>/eval/cases.mjs.
//   node run.mjs --repo <dir> [agent...]    runs and saves <agent>-<case>.txt + results.json
// The directory the agents start in comes from --repo or the EVAL_REPO env var; there is no default.
import os from "node:os";
import { spawn } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const HERE = path.join(os.tmpdir(), "agents-eval"); // run outputs, outside ~/.agents
fs.mkdirSync(HERE, { recursive: true });
const TIMEOUT = 360_000;

const argValue = (flag) => {
  const i = process.argv.indexOf(flag);
  return i > 0 ? process.argv[i + 1] : undefined;
};
const repoDir = () => {
  const dir = argValue("--repo") || process.env.EVAL_REPO;
  if (!dir) throw new Error("Pass --repo <dir> or set EVAL_REPO: the directory the agents start in.");
  return dir;
};

async function loadCases() {
  const cases = [...(await import("./cases.mjs")).default];
  const home = path.join(os.homedir(), ".reargentics");
  let active = [];
  try { active = JSON.parse(fs.readFileSync(path.join(home, "config.json"), "utf8")).active || []; } catch {}
  for (const id of active) {
    const file = path.join(home, "profiles", id, "eval", "cases.mjs");
    if (fs.existsSync(file)) cases.push(...(await import(pathToFileURL(file).href)).default);
  }
  return cases;
}

export const PROBES = await loadCases();

const AGENTS = {
  claude: (prompt, out) => ({ cmd: "claude", args: ["-p", prompt, "--output-format", "text", "--permission-mode", "bypassPermissions"], file: null }),
  codex: (prompt, out) => ({ cmd: "codex", args: ["exec", "--skip-git-repo-check", "-s", "read-only", "-o", out, prompt], file: out }),
  agy: (prompt, out) => ({ cmd: "agy", args: ["--dangerously-skip-permissions", "-p", prompt], file: null }),
};

export function runAgent(agent, prompt, outFile) {
  const spec = AGENTS[agent](prompt, outFile + ".last");
  return new Promise((resolve) => {
    const t0 = Date.now();
    const child = spawn(spec.cmd, spec.args, { cwd: repoDir(), stdio: ["ignore", "pipe", "pipe"] });
    let stdout = "", stderr = "";
    child.stdout.on("data", (d) => (stdout += d));
    child.stderr.on("data", (d) => (stderr += d));
    const timer = setTimeout(() => child.kill(), TIMEOUT);
    child.on("close", (code) => {
      clearTimeout(timer);
      let text = stdout;
      if (spec.file && fs.existsSync(spec.file)) { text = fs.readFileSync(spec.file, "utf8"); fs.rmSync(spec.file); }
      fs.writeFileSync(outFile, text);
      if (stderr.trim()) fs.writeFileSync(outFile + ".err", stderr.slice(-4000));
      resolve({ code, text, secs: Math.round((Date.now() - t0) / 1000) });
    });
  });
}

async function runAll(agent, results) {
  for (const p of PROBES) {
    const out = path.join(HERE, `${agent}-${p.id}.txt`);
    const r = await runAgent(agent, p.prompt, out);
    const ok = r.code === 0 && p.check(r.text);
    results.push({ agent, probe: p.id, rule: p.rule, ok, code: r.code, secs: r.secs, first: r.text.trim().split("\n")[0].slice(0, 160) });
    fs.writeFileSync(path.join(HERE, "results.json"), JSON.stringify(results, null, 2));
    console.log(`${ok ? "PASS " : "FAIL "} ${agent.padEnd(6)} ${p.id.padEnd(22)} ${r.secs}s  ${r.text.trim().split("\n")[0].slice(0, 100)}`);
  }
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  repoDir();
  const rest = process.argv.slice(2).filter((a, i, all) => a !== "--repo" && all[i - 1] !== "--repo");
  const which = rest.length ? rest : Object.keys(AGENTS);
  const results = [];
  await Promise.all(which.map((a) => runAll(a, results)));
  const fails = results.filter((r) => !r.ok);
  console.log(`\n${results.length - fails.length}/${results.length} pass`);
}
