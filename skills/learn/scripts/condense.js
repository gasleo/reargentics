#!/usr/bin/env node
// Condenses a Claude Code, Codex or Antigravity transcript into a readable timeline, for the
// reflection of /learn and to continue a conversation from another agent (--handoff).
// The format is detected from the content. Usage:
//   node condense.js <path.jsonl | session-id> [--since <ISO>] [--handoff] [--out <file>]
//   node condense.js --list [N]            recent sessions of all projects
//   node condense.js --find <text> [N]     sessions whose title, branch or requests mention it
const fs = require("fs");
const path = require("path");
const os = require("os");

const PROJECTS = path.join(os.homedir(), ".claude", "projects");
const CODEX_SESSIONS = path.join(os.homedir(), ".codex", "sessions");
// Antigravity: CLI, app 2.0 and IDE store each conversation in <product>/brain/<id>/.
const AGY_BRAINS = ["antigravity-cli", "antigravity", "antigravity-ide"].map((d) => path.join(os.homedir(), ".gemini", d, "brain"));
// The data directory comes from the machine config; the learning queue lives under it.
const dataDir = () => {
  try {
    const d = JSON.parse(fs.readFileSync(path.join(os.homedir(), ".reargentics", "config.json"), "utf8")).data;
    if (d) return d.replace(/^~(?=[\\/]|$)/, os.homedir());
  } catch {}
  return path.join(os.homedir(), ".reargentics", "data");
};
const LEARNING_QUEUE = path.join(dataDir(), "learning", "queue.jsonl");
const LIMITS = { user: 2000, claude: 500, err: 400, toolLabel: 70, group: 220 };

// Transcripts can carry real tokens (Bearer headers from debug endpoints, secrets in .env files
// read with cat): everything the script prints goes through here.
const SECRETS = [
  [/(authorization\s*[:=]\s*)(bearer\s+)?[\w.\-~+\/=]{12,}/gi, "$1$2[REDACTED]"],
  [/\bbearer\s+[\w.\-~+\/=]{12,}/gi, "Bearer [REDACTED]"],
  [/\beyJ[\w-]{8,}\.[\w-]{8,}\.[\w-]{8,}/g, "[JWT]"],
  [/\b(gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|sk-[A-Za-z0-9-_]{20,}|AKIA[0-9A-Z]{16})\b/g, "[TOKEN]"],
  [/((?:password|passwd|pwd|secret|client_secret|api[_-]?key|token|JIRA_API_KEY)["']?\s*[:=]\s*["']?)[^\s"',;}]{4,}/gi, "$1[REDACTED]"],
  [/(:\/\/[^:\/\s]+:)[^@\s]+@/g, "$1[REDACTED]@"],
];
const redact = (s) => SECRETS.reduce((acc, [re, rep]) => acc.replace(re, rep), s);
const clip = (s, n) => {
  s = String(s ?? "").replace(/\u001b\[[0-9;]*m/g, "").trim();
  return s.length > n ? s.slice(0, n) + ` …(+${s.length - n})` : s;
};
const oneLine = (s) => String(s ?? "").replace(/\s+/g, " ").trim();
const hhmm = (ts) => (ts ? new Date(ts).toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit", hour12: false }) : "--:--");

function readJsonl(file) {
  return fs.readFileSync(file, "utf8").split("\n").filter(Boolean)
    .map((l) => { try { return JSON.parse(l); } catch { return null; } }).filter(Boolean);
}

function allSessions() {
  const out = [];
  for (const dir of fs.readdirSync(PROJECTS)) {
    const full = path.join(PROJECTS, dir);
    if (!fs.statSync(full).isDirectory()) continue;
    for (const f of fs.readdirSync(full)) {
      if (!f.endsWith(".jsonl")) continue;
      const p = path.join(full, f);
      const st = fs.statSync(p);
      out.push({ path: p, id: f.slice(0, -6), project: dir, mtime: st.mtime, size: st.size, agent: "claude" });
    }
  }
  for (const p of walkJsonl(CODEX_SESSIONS)) {
    const meta = codexMeta(p);
    // Codex subagents have their own rollout, hanging from the parent thread: they are not sessions.
    if (!meta || meta.parent_thread_id) continue;
    const st = fs.statSync(p);
    out.push({ path: p, id: meta.id, project: path.basename(meta.cwd || "?"), mtime: st.mtime, size: st.size, agent: "codex" });
  }
  const cwds = queueCwds();
  for (const brain of AGY_BRAINS) {
    for (const id of fs.existsSync(brain) ? fs.readdirSync(brain) : []) {
      const p = agyTranscript(path.join(brain, id));
      if (!p) continue;
      const st = fs.statSync(p);
      out.push({ path: p, id, project: path.basename(cwds.get(id) || "?"), mtime: st.mtime, size: st.size, agent: "agy" });
    }
  }
  return out.sort((a, b) => b.mtime - a.mtime);
}

// The Antigravity transcript has no cwd; the learning queue does (agy-hook records it).
function queueCwds() {
  const m = new Map();
  if (!fs.existsSync(LEARNING_QUEUE)) return m;
  for (const o of readJsonl(LEARNING_QUEUE)) if ((o.session || o.sesion) && o.cwd) m.set(o.session || o.sesion, o.cwd);
  return m;
}

function agyTranscript(convDir) {
  const logs = path.join(convDir, ".system_generated", "logs");
  for (const f of ["transcript_full.jsonl", "transcript.jsonl"]) if (fs.existsSync(path.join(logs, f))) return path.join(logs, f);
  return null;
}

const isAgy = (file) => /[\\/]\.system_generated[\\/]logs[\\/]transcript(_full)?\.jsonl$/.test(file);

function walkJsonl(dir) {
  if (!fs.existsSync(dir)) return [];
  return fs.readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
    const p = path.join(dir, e.name);
    return e.isDirectory() ? walkJsonl(p) : e.name.endsWith(".jsonl") ? [p] : [];
  });
}

// First line of a Codex rollout (session_meta), without reading the whole file.
function codexMeta(file) {
  const fd = fs.openSync(file, "r");
  try {
    const buf = Buffer.alloc(1 << 20);
    const n = fs.readSync(fd, buf, 0, buf.length, 0);
    const first = buf.subarray(0, n).toString("utf8").split("\n")[0];
    const o = JSON.parse(first);
    return o.type === "session_meta" ? o.payload : null;
  } catch { return null; } finally { fs.closeSync(fd); }
}

const isCodex = (file) => codexMeta(file) !== null;

// Light read for listing: title, branch and first request without parsing the whole file.
function peek(file) {
  if (isAgy(file)) return peekAgy(file);
  if (isCodex(file)) return peekCodex(file);
  const L = readJsonl(file);
  const title = [...L].reverse().find((o) => o.type === "custom-title")?.customTitle
    || [...L].reverse().find((o) => o.type === "ai-title")?.aiTitle || "";
  const branches = [...new Set(L.map((o) => o.gitBranch).filter(Boolean))];
  const prompts = L.filter(isUserPrompt).map((o) => textOf(o.message.content));
  return { title, branches, prompts, first: L.find((o) => o.timestamp)?.timestamp };
}

function textOf(content) {
  if (typeof content === "string") return content;
  if (Array.isArray(content)) return content.filter((c) => c.type === "text").map((c) => c.text).join("\n");
  return "";
}

function isUserPrompt(o) {
  if (o.type !== "user" || o.isMeta || o.isCompactSummary) return false;
  const t = textOf(o.message?.content);
  if (!t || Array.isArray(o.message.content) && o.message.content.some((c) => c.type === "tool_result")) return false;
  return !/^<(local-command|command-name|command-message|system-reminder)/.test(t.trim()) && !t.startsWith("[Request interrupted");
}

// Cheap hints for the reflection; the model decides whether they are real corrections. Matches
// English and Spanish phrasings.
const CORRECTION_RE = /^(no[,. !]|no$|nope|not like that|así no|mal\b|wrong\b)|\b(i told you|i said|again|stop (doing|touching)|don't (do|touch|change)|do not (do|touch|change)|that's not|that is not|not what i|why did you|you shouldn't|should not have|te dije|ya te|otra vez|de nuevo|no hagas|no metas|no toques|no tocamos|dejá de|deja de|no era|eso no|no se debe|no debe|no va\b|tampoco|record[áa] que|recuerda que|remember|por qué (hiciste|pusiste|usaste)|no te pedí|equivocad|incorrect|está mal|corregí|revert)/i;
// Evaluated only on what the user typed: pasted text carries other people's phrases.
const CORRECTION = { test: (t) => CORRECTION_RE.test(t.replace(/<pasted_content[\s\S]*?<\/pasted_content>/g, " ").trim().slice(0, 600)) };

// Messages that arrive through the user channel but were not written by the user.
function injected(p, t) {
  if (p.startsWith("<task-notification")) {
    const st = p.match(/<status>([^<]*)/)?.[1] || "?";
    const sm = p.match(/<summary>([^<]*)/)?.[1] || "";
    return `[${t}] TASK ${st === "completed" ? "" : "⚑"}${st}: ${clip(oneLine(sm), 200)}`;
  }
  if (p.startsWith("<agent-message"))
    return `[${t}] SUBAGENT handed back a report (${clip(oneLine(p.replace(/<[^>]+>/g, "")).replace(/^\[Subagent hand-back\][^.]*\.\s*/, ""), 160)})`;
  return null;
}

function toolLabel(name, input = {}) {
  const pick = input.description || input.file_path || input.pattern || input.query || input.url
    || input.command || input.skill || input.prompt || input.action || "";
  const short = name.replace(/^mcp__[^_]+(?:_[^_]+)*?__/, (m) => "mcp:" + m.split("__")[1] + "/");
  return `${short}(${clip(oneLine(redact(String(pick))), LIMITS.toolLabel)})`;
}

// ---------- Codex ----------
// Codex rollouts carry the same event in two forms (raw response_item and normalized
// item_completed); only the normalized one is used.

const codexItems = (L) => L.filter((o) => o.type === "event_msg" && o.payload?.type === "item_completed" && o.payload.item)
  .map((o) => ({ ts: o.timestamp, item: o.payload.item }));
const codexText = (content) => (Array.isArray(content) ? content.map((c) => c.text || "").join("\n") : String(content ?? ""));

function peekCodex(file) {
  const L = readJsonl(file);
  const meta = L[0]?.payload || {};
  const prompts = codexItems(L).filter((x) => x.item.type === "UserMessage").map((x) => codexText(x.item.content));
  return { title: "", branches: meta.git?.branch ? [meta.git.branch] : [], prompts, first: L[0]?.timestamp };
}

function codexToolLabel(item) {
  switch (item.type) {
    case "CommandExecution": {
      const cmd = item.parsed_cmd?.[0]?.cmd || (Array.isArray(item.command) ? item.command[item.command.length - 1] : item.command);
      return { label: `exec(${clip(oneLine(redact(String(cmd ?? ""))), LIMITS.toolLabel)})`, key: "exec:" + oneLine(cmd).slice(0, 60), name: "exec" };
    }
    case "FileChange": {
      const files = Object.keys(item.changes || {}).map((f) => path.basename(f)).join(", ");
      return { label: `edit(${clip(files, LIMITS.toolLabel)})`, key: "edit:" + files, name: "edit" };
    }
    case "McpToolCall": {
      const name = `mcp:${item.server || "?"}/${item.tool || "?"}`;
      return { label: name, key: name, name };
    }
    case "CollabAgentToolCall":
      return { label: `agent:${item.tool}`, key: `agent:${item.tool}`, name: `agent:${item.tool}` };
    default:
      return { label: item.type, key: item.type, name: item.type };
  }
}

function condenseCodex(file, since) {
  const all = readJsonl(file);
  const meta = all[0]?.payload || {};
  const L = all.filter((o) => !since || !o.timestamp || o.timestamp >= since);
  const info = peekCodex(file);
  const lines = [];
  const stats = { prompts: 0, tools: 0, errors: 0, denied: 0, interrupts: 0, compactions: 0, corrections: 0, toolCount: {}, subagents: 0 };
  let group = [];
  let lastErrKey = null;
  const flush = () => {
    if (!group.length) return;
    const counts = {};
    for (const g of group) counts[g] = (counts[g] || 0) + 1;
    lines.push(`        · ${clip(Object.entries(counts).map(([k, n]) => (n > 1 ? `${k}×${n}` : k)).join(" · "), LIMITS.group)}`);
    group = [];
  };

  for (const o of L) {
    const t = hhmm(o.timestamp);
    const p = o.payload || {};
    if (o.type === "event_msg" && p.type === "turn_aborted") { flush(); stats.interrupts++; lines.push(`[${t}] ⚑INTERRUPTED (${p.reason || "?"})`); continue; }
    if (o.type === "compacted" || (o.type === "event_msg" && /compact/i.test(p.type || ""))) { flush(); stats.compactions++; lines.push(`[${t}] ── COMPACTION ──`); continue; }
    if (o.type === "event_msg" && p.type === "task_complete" && p.error?.message) { flush(); lines.push(`[${t}] ⚑TURN CUT: ${clip(oneLine(p.error.message), 200)}`); continue; }
    if (!(o.type === "event_msg" && p.type === "item_completed" && p.item)) continue;
    const item = p.item;
    if (item.type === "Reasoning") continue;
    if (item.type === "UserMessage") {
      flush();
      const txt = codexText(item.content);
      const inj = injected(txt.trim(), t);
      if (inj) { lines.push(inj); continue; }
      stats.prompts++;
      const corr = CORRECTION.test(txt.trim());
      if (corr) stats.corrections++;
      lines.push(`[${t}] USER${corr ? " ⚑correction?" : ""}: ${clip(redact(txt), LIMITS.user)}`);
      continue;
    }
    if (item.type === "AgentMessage") {
      const txt = codexText(item.content);
      if (txt.trim()) { flush(); lines.push(`[${t}] CODEX: ${clip(oneLine(redact(txt)), LIMITS.claude)}`); }
      continue;
    }
    if (item.type === "SubAgentActivity") {
      if (item.kind === "started") { flush(); stats.subagents++; lines.push(`[${t}] SUBAGENT ${item.agent_path || item.agent_thread_id} (${item.model || "?"})`); }
      continue;
    }
    const tool = codexToolLabel(item);
    stats.tools++;
    stats.toolCount[tool.name] = (stats.toolCount[tool.name] || 0) + 1;
    const status = String(item.status || "").toLowerCase();
    const failed = status === "failed" || (item.exit_code != null && item.exit_code !== 0);
    if (/declined|rejected|denied/.test(status)) {
      flush(); stats.denied++;
      lines.push(`[${t}] ⚑REJECTED ${tool.label}`);
    } else if (failed) {
      flush(); stats.errors++;
      const body = item.aggregated_output || item.stderr || item.error?.message || item.error || "";
      const retry = lastErrKey === tool.key ? " ⚑retry" : "";
      lines.push(`[${t}] ⚑ERROR ${tool.label}${retry}${item.exit_code != null ? ` (exit ${item.exit_code})` : ""}: ${clip(oneLine(redact(String(body))), LIMITS.err)}`);
      lastErrKey = tool.key;
    } else {
      group.push(tool.label);
    }
  }
  flush();

  const ts = L.filter((o) => o.timestamp).map((o) => o.timestamp);
  const model = [...all].reverse().find((o) => o.type === "turn_context")?.payload?.model || "?";
  const topTools = Object.entries(stats.toolCount).sort((a, b) => b[1] - a[1]).slice(0, 8).map(([k, n]) => `${k}×${n}`).join(", ");
  return [
    `# Session ${meta.id} (Codex, ${model})`,
    `- title: ${clip(oneLine(info.prompts[0] || ""), 80) || "—"}`,
    `- project: ${path.basename(meta.cwd || "?")} · branches: ${info.branches.join(", ") || "—"}`,
    `- from ${ts[0] || "?"} to ${ts[ts.length - 1] || "?"}`,
    `- requests: ${stats.prompts} · tools: ${stats.tools} · errors: ${stats.errors} · rejections: ${stats.denied} · interruptions: ${stats.interrupts} · compactions: ${stats.compactions} · possible corrections: ${stats.corrections} · subagents: ${stats.subagents}`,
    `- most used tools: ${topTools || "—"}`,
    "",
    "Marks: ⚑correction? (heuristic, verify) · ⚑ERROR · ⚑retry (same command that failed before) · ⚑REJECTED · ⚑INTERRUPTED. `·` lines group successful calls.",
    "",
  ].concat(lines).join("\n");
}

// ---------- Antigravity ----------
// Each line is a step: USER_INPUT, PLANNER_RESPONSE (text and tool_calls) and the results of
// those tools, in order. A command that exits with a non-zero code has status DONE and the
// code in the text ("Command exited with code 1").

// After </USER_REQUEST> Antigravity appends its own metadata (time, model changes).
const agyUserText = (s) => String(s ?? "").match(/<USER_REQUEST>\s*([\s\S]*?)\s*<\/USER_REQUEST>/)?.[1] ?? String(s ?? "");
const unquote = (v) => { try { return typeof v === "string" && v.startsWith('"') ? JSON.parse(v) : v; } catch { return v; } };

function peekAgy(file) {
  const L = readJsonl(file);
  const prompts = L.filter((s) => s.type === "USER_INPUT").map((s) => agyUserText(s.content));
  return { title: "", branches: [], prompts, first: L[0]?.created_at };
}

function agyToolLabel(call) {
  const a = call.args || {};
  const pick = unquote(a.toolSummary) || unquote(a.CommandLine) || unquote(a.AbsolutePath) || unquote(a.TargetFile) || unquote(a.Query) || "";
  return { label: `${call.name}(${clip(oneLine(redact(String(pick))), LIMITS.toolLabel)})`, key: call.name + ":" + oneLine(unquote(a.CommandLine) || unquote(a.AbsolutePath) || "").slice(0, 60), name: call.name };
}

function condenseAgy(file, since) {
  const all = readJsonl(file);
  const L = all.filter((s) => !since || !s.created_at || s.created_at >= since);
  const id = path.basename(path.dirname(path.dirname(path.dirname(file))));
  const info = peekAgy(file);
  const lines = [];
  const stats = { prompts: 0, tools: 0, errors: 0, denied: 0, interrupts: 0, compactions: 0, corrections: 0, toolCount: {}, subagents: 0 };
  const pending = [];
  let group = [];
  let lastErrKey = null;
  let model = "?";
  const flush = () => {
    if (!group.length) return;
    const counts = {};
    for (const g of group) counts[g] = (counts[g] || 0) + 1;
    lines.push(`        · ${clip(Object.entries(counts).map(([k, n]) => (n > 1 ? `${k}×${n}` : k)).join(" · "), LIMITS.group)}`);
    group = [];
  };

  for (const s of L) {
    const t = hhmm(s.created_at);
    if (s.type === "USER_INPUT") {
      flush();
      const txt = agyUserText(s.content);
      const inj = injected(txt.trim(), t);
      if (inj) { lines.push(inj); continue; }
      stats.prompts++;
      const corr = CORRECTION.test(txt.trim());
      if (corr) stats.corrections++;
      lines.push(`[${t}] USER${corr ? " ⚑correction?" : ""}: ${clip(redact(txt), LIMITS.user)}`);
      continue;
    }
    if (s.type === "PLANNER_RESPONSE") {
      if (s.model) model = s.model;
      if (String(s.content ?? "").trim()) { flush(); lines.push(`[${t}] AGY: ${clip(oneLine(redact(s.content)), LIMITS.claude)}`); }
      for (const c of s.tool_calls || []) {
        const tool = agyToolLabel(c);
        stats.tools++;
        stats.toolCount[tool.name] = (stats.toolCount[tool.name] || 0) + 1;
        if (c.name === "invoke_subagent") stats.subagents++;
        pending.push(tool);
      }
      continue;
    }
    // Result of a tool: paired with the next pending call.
    const tool = pending.shift() || { label: s.type?.toLowerCase() || "?", key: s.type || "?" };
    const code = Number(String(s.content ?? "").match(/Command exited with code (-?\d+)/)?.[1] ?? 0);
    const body = s.error || String(s.content ?? "").split("Command output:").pop();
    if (/denied|rejected/i.test(s.error || "")) {
      flush(); stats.denied++;
      lines.push(`[${t}] ⚑REJECTED ${tool.label}: ${clip(oneLine(s.error), 200)}`);
    } else if (s.status === "ERROR" || code !== 0) {
      flush(); stats.errors++;
      const retry = lastErrKey === tool.key ? " ⚑retry" : "";
      lines.push(`[${t}] ⚑ERROR ${tool.label}${retry}${code ? ` (exit ${code})` : ""}: ${clip(oneLine(redact(body)), LIMITS.err)}`);
      lastErrKey = tool.key;
    } else if (s.status === "CANCELED" || s.status === "CANCELLED") {
      flush(); stats.interrupts++; lines.push(`[${t}] ⚑INTERRUPTED ${tool.label}`);
    } else {
      group.push(tool.label);
    }
  }
  flush();

  const ts = L.filter((s) => s.created_at).map((s) => s.created_at);
  const topTools = Object.entries(stats.toolCount).sort((a, b) => b[1] - a[1]).slice(0, 8).map(([k, n]) => `${k}×${n}`).join(", ");
  const cwd = queueCwds().get(id);
  return [
    `# Session ${id} (Antigravity, ${model})`,
    `- title: ${clip(oneLine(info.prompts[0] || ""), 80) || "—"}`,
    `- project: ${cwd ? path.basename(cwd) : "?"} · branches: —`,
    `- from ${ts[0] || "?"} to ${ts[ts.length - 1] || "?"}`,
    `- requests: ${stats.prompts} · tools: ${stats.tools} · errors: ${stats.errors} · rejections: ${stats.denied} · interruptions: ${stats.interrupts} · compactions: ${stats.compactions} · possible corrections: ${stats.corrections} · subagents: ${stats.subagents}`,
    `- most used tools: ${topTools || "—"}`,
    "",
    "Marks: ⚑correction? (heuristic, verify) · ⚑ERROR · ⚑retry (same command that failed before) · ⚑REJECTED · ⚑INTERRUPTED. `·` lines group successful calls.",
    "",
  ].concat(lines).join("\n");
}

function condense(file, since) {
  if (isAgy(file)) return condenseAgy(file, since);
  if (isCodex(file)) return condenseCodex(file, since);
  const L = readJsonl(file).filter((o) => !since || !o.timestamp || o.timestamp >= since);
  const id = path.basename(file, ".jsonl");
  const info = peek(file);
  const lines = [];
  const stats = { prompts: 0, tools: 0, errors: 0, denied: 0, interrupts: 0, compactions: 0, corrections: 0, toolCount: {} };
  const pending = new Map(); // tool_use_id -> {label, key}
  let group = [];
  let lastErrKey = null;

  const flush = () => {
    if (!group.length) return;
    const counts = {};
    for (const g of group) counts[g] = (counts[g] || 0) + 1;
    const txt = Object.entries(counts).map(([k, n]) => (n > 1 ? `${k}×${n}` : k)).join(" · ");
    lines.push(`        · ${clip(txt, LIMITS.group)}`);
    group = [];
  };

  for (const o of L) {
    const t = hhmm(o.timestamp);
    if (o.type === "system" && o.subtype === "compact_boundary") {
      flush(); stats.compactions++;
      lines.push(`[${t}] ── COMPACTION (${o.compactMetadata?.trigger || "?"}) ──`);
      continue;
    }
    if (o.type === "user" && typeof o.message?.content === "string" && /^<command-name>/.test(o.message.content)) {
      const m = o.message.content.match(/<command-name>([^<]+)<\/command-name>[\s\S]*?<command-args>([^<]*)<\/command-args>/);
      if (m && !["/clear", "/model", "/rename"].includes(m[1])) { flush(); lines.push(`[${t}] SLASH ${m[1]} ${clip(m[2], 120)}`); }
      continue;
    }
    if (o.type === "attachment" && o.attachment?.type === "queued_command") {
      const raw = o.attachment.prompt;
      const p = typeof raw === "string" ? raw : textOf(raw) || (raw?.text ?? (raw ? JSON.stringify(raw) : ""));
      flush();
      const inj = injected(p, t);
      if (inj) lines.push(inj);
      else { stats.prompts++; lines.push(`[${t}] USER (mid-turn)${CORRECTION.test(p.trim()) ? " ⚑correction?" : ""}: ${clip(redact(p), LIMITS.user)}`); }
      continue;
    }
    if (isUserPrompt(o)) {
      flush();
      const txt = textOf(o.message.content);
      const inj = injected(txt.trim(), t);
      if (inj) { lines.push(inj); continue; }
      stats.prompts++;
      const corr = CORRECTION.test(txt.trim());
      if (corr) stats.corrections++;
      lines.push(`[${t}] USER${corr ? " ⚑correction?" : ""}: ${clip(redact(txt), LIMITS.user)}`);
      continue;
    }
    if (o.type === "user" && Array.isArray(o.message?.content)) {
      for (const c of o.message.content) {
        if (c.type === "text" && c.text.startsWith("[Request interrupted")) {
          flush(); stats.interrupts++; lines.push(`[${t}] ⚑INTERRUPTED by the user`);
        }
        if (c.type !== "tool_result") continue;
        const p = pending.get(c.tool_use_id) || { label: "?", key: "?" };
        const body = typeof c.content === "string" ? c.content : textOf(c.content);
        if (/doesn't want to proceed|tool use was rejected/i.test(body)) {
          flush(); stats.denied++;
          const reason = body.match(/the user said:\s*([\s\S]*)/i)?.[1];
          lines.push(`[${t}] ⚑REJECTED ${p.label}${reason ? ` — user: ${clip(redact(reason), 300)}` : ""}`);
        } else if (c.is_error) {
          flush(); stats.errors++;
          const retry = lastErrKey === p.key ? " ⚑retry" : "";
          lines.push(`[${t}] ⚑ERROR ${p.label}${retry}: ${clip(oneLine(redact(body)), LIMITS.err)}`);
          lastErrKey = p.key;
        } else {
          group.push(p.label.replace(/\(.*\)$/, "") === "Read" ? "Read" : p.label);
        }
      }
      continue;
    }
    if (o.type === "assistant" && Array.isArray(o.message?.content) && !o.isSidechain) {
      for (const c of o.message.content) {
        if (c.type === "text" && c.text.trim()) { flush(); lines.push(`[${t}] CLAUDE: ${clip(oneLine(redact(c.text)), LIMITS.claude)}`); }
        if (c.type === "tool_use") {
          stats.tools++;
          stats.toolCount[c.name] = (stats.toolCount[c.name] || 0) + 1;
          const label = toolLabel(c.name, c.input);
          pending.set(c.id, { label, key: c.name + ":" + oneLine(c.input?.command || c.input?.file_path || c.input?.pattern || "").slice(0, 60) });
        }
      }
    }
  }
  flush();

  const subDir = path.join(path.dirname(file), id, "subagents");
  const subagents = fs.existsSync(subDir) ? fs.readdirSync(subDir).filter((f) => f.endsWith(".jsonl")).length : 0;
  const ts = L.filter((o) => o.timestamp).map((o) => o.timestamp);
  const topTools = Object.entries(stats.toolCount).sort((a, b) => b[1] - a[1]).slice(0, 8).map(([k, n]) => `${k}×${n}`).join(", ");
  const header = [
    `# Session ${id}`,
    `- title: ${info.title || "—"}`,
    `- project: ${path.basename(path.dirname(file))} · branches: ${info.branches.join(", ") || "—"}`,
    `- from ${ts[0] || "?"} to ${ts[ts.length - 1] || "?"}`,
    `- requests: ${stats.prompts} · tools: ${stats.tools} · errors: ${stats.errors} · rejections: ${stats.denied} · interruptions: ${stats.interrupts} · compactions: ${stats.compactions} · possible corrections: ${stats.corrections} · subagents: ${subagents}`,
    `- most used tools: ${topTools || "—"}`,
    "",
    "Marks: ⚑correction? (heuristic, verify) · ⚑ERROR · ⚑retry (same command that failed before) · ⚑REJECTED · ⚑INTERRUPTED. `·` lines group successful calls.",
    "",
  ];
  return header.concat(lines).join("\n");
}

function resolve(arg) {
  if (fs.existsSync(arg)) return arg;
  const hit = allSessions().find((s) => s.id === arg || s.id.startsWith(arg));
  if (!hit) throw new Error(`Session not found: ${arg}`);
  return hit.path;
}

const args = process.argv.slice(2);
// --handoff: continuing the conversation from another agent needs more agent text and error
// output than reflecting does; secret redaction is the same.
if (args.includes("--handoff")) Object.assign(LIMITS, { user: 6000, claude: 3000, err: 1500, toolLabel: 120, group: 600 });
if (args[0] === "--list" || args[0] === "--find") {
  const needle = args[0] === "--find" ? args[1] : null;
  const n = Number(args[needle ? 2 : 1]) || 15;
  const rows = [];
  for (const s of allSessions()) {
    if (rows.length >= n) break;
    if (s.size < 2000) continue;
    const p = peek(s.path);
    if (needle) {
      const hay = [p.title, ...p.branches, ...p.prompts].join("\n").toLowerCase();
      if (!hay.includes(needle.toLowerCase())) continue;
    }
    rows.push(`${s.id}  ${s.mtime.toISOString().slice(0, 16)}  ${(s.size / 1e6).toFixed(1)}MB  ${s.agent.padEnd(6)}  ${s.project.slice(0, 45)}  ${p.title || clip(oneLine(p.prompts[0] || ""), 60)}`);
  }
  console.log(rows.join("\n") || "(no results)");
} else if (args[0]) {
  const si = args.indexOf("--since");
  const out = condense(resolve(args[0]), si > 0 ? new Date(args[si + 1]).toISOString() : null);
  const o = args.indexOf("--out");
  if (o > 0) { fs.mkdirSync(path.dirname(args[o + 1]), { recursive: true }); fs.writeFileSync(args[o + 1], out); console.log(`${args[o + 1]} (${out.split("\n").length} lines, ${(out.length / 1024).toFixed(0)} KB)`); }
  else process.stdout.write(out);
} else {
  console.error("usage: condense.js <session|path.jsonl> [--since ISO] [--handoff] [--out f] | --list [N] | --find <text> [N]");
  process.exit(1);
}
