#!/usr/bin/env node
// Sincroniza la configuración de agentes hacia los formatos propios de cada agente (Claude Code,
// Codex, Antigravity).
//
//   node scripts/sync-agents.mjs --home           # usuario: núcleo + perfiles → ~/.agents → ~/.claude, ~/.codex y ~/.gemini
//   node scripts/sync-agents.mjs --repo <ruta>    # repo de Claude → AGENTS.md, .agents/ y .codex/ locales
//   --check                                       # en cualquier modo: falla si algo quedó desactualizado
//
// Modo repo: el repo versiona solo la configuración de Claude Code (CLAUDE.md, .claude/, .mcp.json).
// Lo que necesitan Codex y Antigravity se genera en el clon local y se excluye en
// .git/info/exclude, que no viaja con push ni clone: el repo no se entera.
//
// Por qué copias y no symlinks: git en Windows sin modo desarrollador no crea symlinks y los
// deja como archivos de texto. En --home no hay git de por medio y se usan junctions/symlinks.

import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const args = new Set(process.argv.slice(2));
const CHECK = args.has("--check");
const HOME = args.has("--home");
const argv = process.argv.slice(2);
const REPO = argv.includes("--repo") ? argv[argv.indexOf("--repo") + 1] : null;

const drift = [];
const warnings = []; // no bloquean --check: cosas que el script decide no tocar
const log = (msg) => console.log(msg);

// ---------- utilidades ----------

const read = (p) => (fs.existsSync(p) ? fs.readFileSync(p, "utf8") : null);
const sameText = (a, b) => a !== null && b !== null && a.replace(/\r/g, "") === b.replace(/\r/g, "");

function writeIfChanged(file, content, label = file) {
  if (sameText(read(file), content)) return;
  if (CHECK) return drift.push(`desactualizado: ${label}`);
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, content);
  log(`  escrito  ${label}`);
}

function removePath(p, label = p) {
  if (!fs.existsSync(p)) return;
  if (CHECK) return drift.push(`sobra: ${label}`);
  fs.rmSync(p, { recursive: true, force: true });
  log(`  borrado  ${label}`);
}

const listDir = (dir) => (fs.existsSync(dir) ? fs.readdirSync(dir, { withFileTypes: true }) : []);

function listFiles(dir, base = dir) {
  return listDir(dir).flatMap((e) => {
    const full = path.join(dir, e.name);
    return e.isDirectory() ? listFiles(full, base) : [path.relative(base, full)];
  });
}

// Espeja src en dst: copia lo que cambió y borra lo que ya no está en src.
function mirrorDir(src, dst, label) {
  const want = new Set(listFiles(src));
  for (const rel of want) {
    const s = path.join(src, rel);
    const d = path.join(dst, rel);
    const buf = fs.readFileSync(s);
    const cur = fs.existsSync(d) ? fs.readFileSync(d) : null;
    const isText = !buf.includes(0);
    const equal = cur && (isText ? sameText(cur.toString("utf8"), buf.toString("utf8")) : cur.equals(buf));
    if (equal) continue;
    if (CHECK) { drift.push(`desactualizado: ${label}/${rel}`); continue; }
    fs.mkdirSync(path.dirname(d), { recursive: true });
    fs.writeFileSync(d, buf);
  }
  for (const rel of listFiles(dst)) if (!want.has(rel)) removePath(path.join(dst, rel), `${label}/${rel}`);
}

// Frontmatter YAML plano (clave: valor), que es todo lo que usan agentes y skills.
function parseFrontmatter(text) {
  const m = text.replace(/\r/g, "").match(/^---\n([\s\S]*?)\n---\n?([\s\S]*)$/);
  if (!m) return null;
  const meta = {};
  for (const line of m[1].split("\n")) {
    const kv = line.match(/^([A-Za-z0-9_-]+):\s*(.*)$/);
    if (!kv) continue;
    let v = kv[2].trim();
    if (/^(["']).*\1$/.test(v)) v = v.slice(1, -1);
    meta[kv[1]] = v;
  }
  return { meta, body: m[2].trim() + "\n" };
}

// ---------- TOML ----------

const tomlStr = (s) => JSON.stringify(s); // un string JSON es un basic string TOML válido
const tomlKey = (k) => (/^[A-Za-z0-9_-]+$/.test(k) ? k : tomlStr(k));
const tomlMultiline = (s) => (s.includes("'''") ? tomlStr(s) : `'''\n${s}'''`);
const tomlArray = (xs) => `[${xs.map(tomlStr).join(", ")}]`;

function agentToToml(meta, body, source) {
  const tools = (meta["claude-tools"] ?? "").split(",").map((t) => t.trim()).filter(Boolean);
  // Sin Write/Edit en Claude equivale a no escribir archivos: en Codex, sandbox de solo lectura.
  const readOnly = tools.length > 0 && !tools.some((t) => t === "Write" || t === "Edit");
  return [
    `# Generado por scripts/sync-agents.mjs desde ${source}. No editar: editá el original.`,
    `name = ${tomlStr(meta.name)}`,
    `description = ${tomlStr(meta.description ?? "")}`,
    ...(readOnly ? [`sandbox_mode = "read-only"`] : []),
    `developer_instructions = ${tomlMultiline(body)}`,
    "",
  ].join("\n");
}

// .mcp.json (formato de Claude Code, el más difundido) → tablas [mcp_servers.*] de Codex.
function mcpToToml(servers) {
  const out = [];
  for (const [name, s] of Object.entries(servers)) {
    out.push(`[mcp_servers.${tomlKey(name)}]`);
    if (s.url) {
      out.push(`url = ${tomlStr(s.url)}`);
      if (s.headers && Object.keys(s.headers).length) {
        out.push(`http_headers = { ${Object.entries(s.headers).map(([k, v]) => `${tomlKey(k)} = ${tomlStr(v)}`).join(", ")} }`);
      }
    } else {
      out.push(`command = ${tomlStr(s.command)}`);
      if (s.args?.length) out.push(`args = ${tomlArray(s.args)}`);
      if (s.cwd) out.push(`cwd = ${tomlStr(s.cwd)}`);
      // Claude expande "${VAR}"; Codex no, pero puede heredar la variable del entorno.
      const env = Object.entries(s.env ?? {});
      const passthrough = env.filter(([k, v]) => v === `\${${k}}`).map(([k]) => k);
      const literal = env.filter(([k, v]) => v !== `\${${k}}`);
      if (literal.length) out.push(`env = { ${literal.map(([k, v]) => `${tomlKey(k)} = ${tomlStr(v)}`).join(", ")} }`);
      if (passthrough.length) out.push(`env_vars = ${tomlArray(passthrough)}`);
    }
    out.push("");
  }
  return out.join("\n");
}

// ---------- pasos comunes ----------

// La fuente de un subagente usa `claude-tools` / `claude-model`, no `tools` / `model`: Antigravity
// lee .agents/agents directo, espera `tools` como lista con sus propios nombres y `model` en
// inherit|flash|pro, y descarta en silencio el agente que no cumple. Las claves que no conoce
// las ignora.
function loadAgents(dir, label) {
  const agents = listDir(dir)
    .filter((e) => e.isFile() && e.name.endsWith(".md"))
    .map((e) => ({ file: e.name, text: fs.readFileSync(path.join(dir, e.name), "utf8") }))
    .map((a) => ({ ...a, fm: parseFrontmatter(a.text) }))
    .filter((a) => a.fm?.meta.name);
  for (const a of agents) {
    const bare = ["tools", "model"].filter((k) => k in a.fm.meta);
    if (bare.length) drift.push(`${label}/${a.file}: usa ${bare.join(", ")}; Antigravity descarta el agente. Renombralo a ${bare.map((k) => "claude-" + k).join(", ")}`);
  }
  return agents;
}

// Copia para Claude Code: las claves claude-* vuelven a su nombre nativo.
const claudeAgentText = (text) =>
  text.replace(/^(---\r?\n[\s\S]*?\r?\n---)/, (fm) => fm.replace(/^claude-(tools|model):/gm, "$1:"));

function syncClaudeAgents(agents, dir, label) {
  let st = null;
  try { st = fs.lstatSync(dir); } catch {}
  if (st?.isSymbolicLink()) {
    // Antes era un enlace a la fuente; con claude-* hace falta una copia traducida.
    if (CHECK) return drift.push(`${label} es un enlace; tiene que ser una copia generada`);
    fs.unlinkSync(dir);
    log(`  quitado  enlace ${label}`);
  }
  for (const a of agents) writeIfChanged(path.join(dir, a.file), claudeAgentText(a.text), `${label}/${a.file}`);
  for (const e of listDir(dir)) {
    if (e.name !== "README.md" && e.name.endsWith(".md") && !agents.some((a) => a.file === e.name)) removePath(path.join(dir, e.name), `${label}/${e.name}`);
  }
}

// Antigravity corta cada archivo de reglas en 24.000 bytes; lo que sigue no llega al modelo.
const RULE_LIMIT = 24000;
function checkRuleSize(text, label) {
  const n = Buffer.byteLength(text ?? "", "utf8");
  if (n > RULE_LIMIT) drift.push(`${label} pesa ${n} bytes; Antigravity lo trunca en ${RULE_LIMIT}`);
}

function syncCodexAgents(agents, codexAgentsDir, sourceLabel, targetLabel) {
  const want = new Set();
  for (const a of agents) {
    const out = `${a.fm.meta.name}.toml`;
    want.add(out);
    writeIfChanged(path.join(codexAgentsDir, out), agentToToml(a.fm.meta, a.fm.body, `${sourceLabel}/${a.file}`), `${targetLabel}/${out}`);
  }
  for (const e of listDir(codexAgentsDir)) {
    if (e.name.endsWith(".toml") && !want.has(e.name)) removePath(path.join(codexAgentsDir, e.name), `${targetLabel}/${e.name}`);
  }
}

// ---------- modo repo (overlay local) ----------

const OVERLAY_START = "# >>> reargentics: generado por sync-agents.mjs --repo";
const OVERLAY_END = "# <<< reargentics";

const git = (root, ...a) => execFileSync("git", ["-C", root, ...a], { encoding: "utf8" }).trim();

// Inversa de claudeAgentText: la copia para Antigravity no puede llevar tools/model de Claude.
const agnosticAgentText = (text) =>
  text.replace(/^(---\r?\n[\s\S]*?\r?\n---)/, (fm) => fm.replace(/^(tools|model):/gm, "claude-$1:"));

function syncRepo(root) {
  const rel = (...p) => path.join(root, ...p);
  log(`repo: ${root}`);
  const tracked = new Set(git(root, "ls-files").split("\n").filter(Boolean));
  const isTracked = (p) => [...tracked].some((f) => f === p || f.startsWith(p + "/"));
  const generated = [];
  const gen = (p) => { if (isTracked(p)) { warnings.push(`${p} está versionado; no se toca`); return false; } generated.push(p); return true; };

  // Instrucciones: Codex y Antigravity leen AGENTS.md.
  if (gen("AGENTS.md")) {
    const claude = read(rel("CLAUDE.md"));
    if (claude !== null) { writeIfChanged(rel("AGENTS.md"), claude, "AGENTS.md"); checkRuleSize(claude, "CLAUDE.md"); }
  }

  // Skills: Codex y Antigravity leen .agents/skills. Las entradas que no son carpeta (un symlink
  // que git guardó como texto) se saltean.
  const skills = listDir(rel(".claude", "skills")).filter((e) => e.isDirectory()).map((e) => e.name);
  for (const s of skills) if (gen(`.agents/skills/${s}`)) mirrorDir(rel(".claude", "skills", s), rel(".agents", "skills", s), `.agents/skills/${s}`);

  // Subagentes: Antigravity lee .agents/agents; Codex, .codex/agents/*.toml.
  const agents = listDir(rel(".claude", "agents"))
    .filter((e) => e.isFile() && e.name.endsWith(".md") && e.name !== "README.md")
    .map((e) => ({ file: e.name, text: agnosticAgentText(fs.readFileSync(rel(".claude", "agents", e.name), "utf8")) }))
    .map((a) => ({ ...a, fm: parseFrontmatter(a.text) }))
    .filter((a) => a.fm?.meta.name);
  for (const a of agents) if (gen(`.agents/agents/${a.file}`)) writeIfChanged(rel(".agents", "agents", a.file), a.text, `.agents/agents/${a.file}`);
  if (gen(".codex")) {
    syncCodexAgents(agents, rel(".codex", "agents"), ".claude/agents", ".codex/agents");
    const mcp = JSON.parse(read(rel(".mcp.json")) ?? '{"mcpServers":{}}').mcpServers ?? {};
    writeIfChanged(rel(".codex", "config.toml"), mcpToToml(mcp), ".codex/config.toml");
  }

  // Lo generado antes y que ya no corresponde se borra; solo lo que figura en el bloque anterior.
  const excludeFile = path.resolve(root, git(root, "rev-parse", "--git-common-dir"), "info", "exclude");
  const cur = read(excludeFile) ?? "";
  const re = new RegExp(`${escapeRe(OVERLAY_START)}\\r?\\n([\\s\\S]*?)${escapeRe(OVERLAY_END)}\\r?\\n?`);
  const before = (cur.match(re)?.[1] ?? "").split(/\r?\n/).filter(Boolean).map((l) => l.replace(/^\//, ""));
  for (const p of before) if (!generated.includes(p) && !isTracked(p)) removePath(rel(p), p);
  const block = `${OVERLAY_START}\n${generated.map((p) => "/" + p).join("\n")}\n${OVERLAY_END}\n`;
  const next = re.test(cur) ? cur.replace(re, block) : cur + (cur.endsWith("\n") || !cur ? "" : "\n") + block;
  writeIfChanged(excludeFile, next, ".git/info/exclude");
}

// ---------- composition (core + profiles → ~/.agents) ----------

// Built-in commands of the supported agents and terms that trigger other skills. A skill with one
// of these names would shadow the built-in or be loaded by mistake.
const RESERVED = new Set([
  "resume", "review", "init", "compact", "clear", "config", "cost", "memory", "model", "help", "status",
  "agents", "mcp", "hooks", "plugin", "login", "logout", "doctor", "new", "diff", "mention", "approvals",
  "quit", "exit", "permissions", "add-dir", "bug", "release-notes", "security-review", "pr-comments",
  "handoff", "handover", "continue",
]);

const expandHome = (p, home) => p.replace(/^~(?=$|[\\/])/, home).replace(/\\/g, "/");

function loadConfig(home) {
  const file = path.join(home, ".reargentics", "config.json");
  const text = read(file);
  if (text === null) return null;
  const cfg = JSON.parse(text);
  cfg.dir = path.join(home, ".reargentics");
  cfg.data = expandHome(cfg.data ?? "~/.reargentics/data", home);
  return cfg;
}

function profileVars(cfg, id, home) {
  const p = cfg.profiles[id];
  const root = expandHome(p.vault?.root ?? cfg.vault.root, home);
  const base = `${root}/${p.main}`;
  const v = { "profile.id": id, "profile.main": p.main, "vault.root": root, "vault.profile": base };
  for (const k of ["backlog", "bugs", "review", "notes", "config", "timetracker"]) v[`vault.${k}`] = `${base}/${k}`;
  return v;
}

const resolveText = (text, vars) => text.replace(/\{\{([a-z.]+)\}\}/g, (m, k) => (k in vars ? vars[k] : m));
const isTextFile = (f) => /\.(md|json|toml|txt|ya?ml|mjs|js|html|css|puml)$/i.test(f);

function writeResolved(src, dst, vars, label, written) {
  for (const rel of listFiles(src)) {
    const s = path.join(src, rel);
    const d = path.join(dst, rel);
    written.add(path.relative(AGENTS_OUT, d).replace(/\\/g, "/"));
    if (isTextFile(rel)) writeIfChanged(d, resolveText(fs.readFileSync(s, "utf8"), vars), `${label}/${rel.replace(/\\/g, "/")}`);
    else {
      const buf = fs.readFileSync(s);
      const cur = fs.existsSync(d) ? fs.readFileSync(d) : null;
      if (cur?.equals(buf)) continue;
      if (CHECK) { drift.push(`desactualizado: ${label}/${rel}`); continue; }
      fs.mkdirSync(path.dirname(d), { recursive: true });
      fs.writeFileSync(d, buf);
    }
  }
}

function mergeJson(parts, key, label) {
  const out = {};
  for (const { name, obj } of parts) {
    for (const [k, v] of Object.entries(obj?.[key] ?? {})) {
      if (key === "mcpServers") {
        if (k in out) drift.push(`${label}: «${k}» definido dos veces (${name})`);
        out[k] = v;
      } else (out[k] ??= []).push(...v);
    }
  }
  return { [key]: out };
}

let AGENTS_OUT = null;

function compose(home) {
  const cfg = loadConfig(home);
  if (!cfg) return log("sin ~/.reargentics/config.json: se usa ~/.agents tal cual");
  const core = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
  const out = path.join(home, ".agents");
  AGENTS_OUT = out;
  const coreVars = { home: home.replace(/\\/g, "/"), agents: out.replace(/\\/g, "/"), reargentics: core.replace(/\\/g, "/"), data: cfg.data };
  log(`componer: ${core} + ${cfg.active.join(", ")} → ${out}`);

  const tracked = new Set(git(core, "ls-files").split("\n").filter(Boolean));
  // Every folder in core/skills is a core skill; third-party skills live only in ~/.agents/skills.
  const coreSkills = listDir(path.join(core, "skills")).filter((e) => e.isDirectory()).map((e) => e.name);

  // ~/.agents was a junction to the core: becomes a real, generated folder. Skills installed there by
  // other tools (not tracked in the core) move along.
  let st = null;
  try { st = fs.lstatSync(out); } catch {}
  if (st?.isSymbolicLink()) {
    if (CHECK) return drift.push("~/.agents es un enlace; falta componer");
    const foreign = listDir(path.join(core, "skills")).filter((e) => !coreSkills.includes(e.name)).map((e) => e.name);
    fs.unlinkSync(out);
    fs.mkdirSync(path.join(out, "skills"), { recursive: true });
    for (const f of foreign) fs.renameSync(path.join(core, "skills", f), path.join(out, "skills", f));
    log(`  ~/.agents pasa a carpeta compuesta (${foreign.length} skills de terceros movidas)`);
  }

  const sources = [{ name: "core", dir: core, vars: coreVars }];
  for (const id of cfg.active) {
    const dir = path.join(cfg.dir, "profiles", id);
    if (!fs.existsSync(dir)) { drift.push(`perfil activo sin carpeta: ${dir}`); continue; }
    sources.push({ name: id, dir, vars: { ...coreVars, ...profileVars(cfg, id, home) } });
  }

  const written = new Set();
  const owner = new Map();
  for (const s of sources) {
    for (const kind of ["skills", "agents", "docs"]) {
      const base = path.join(s.dir, kind);
      for (const e of listDir(base)) {
        if (s.name === "core" && kind === "skills" && !coreSkills.includes(e.name)) continue;
        const key = `${kind}/${e.name}`;
        if (owner.has(key)) { drift.push(`${key} está en ${owner.get(key)} y en ${s.name}`); continue; }
        owner.set(key, s.name);
        if (kind === "skills" && RESERVED.has(e.name)) drift.push(`skill con nombre reservado: ${e.name} (${s.name})`);
        if (e.isDirectory()) writeResolved(path.join(base, e.name), path.join(out, kind, e.name), s.vars, `~/.agents/${key}`, written);
        else if (e.isFile()) {
          written.add(key);
          writeIfChanged(path.join(out, kind, e.name), resolveText(fs.readFileSync(path.join(base, e.name), "utf8"), s.vars), `~/.agents/${key}`);
        }
      }
    }
  }

  // Instructions: core base + each profile + generated vault section.
  const parts = [`<!-- Generado por reargentics (sync-agents.mjs --home) desde ${coreVars.reargentics}/AGENTS.base.md y los perfiles activos. No editar. -->\n`];
  for (const s of sources) {
    const f = path.join(s.dir, s.name === "core" ? "AGENTS.base.md" : "profile.md");
    const t = read(f);
    if (t !== null) parts.push(resolveText(t, s.vars).trim() + "\n");
  }
  const rows = cfg.active.map((id) => {
    const v = profileVars(cfg, id, home);
    const p = cfg.profiles[id];
    return `| \`${id}\` | \`${v["vault.profile"]}\` | ${p.ticketPattern ? `\`${p.ticketPattern}\`` : "—"} | ${(p.repos ?? []).map((r) => `\`${r}\``).join(", ") || "—"} |`;
  });
  parts.push(`# Vault\n\nDocuments for people live in the vault (format: ${cfg.vault.format ?? "markdown"}), one folder per profile: \`backlog/<TICKET>/\` (PRD, plans, \`RESUME.md\`, \`assets/\`, \`db/\`, \`resolver/\` with the run's contracts and flow journal), \`config/\`, \`timetracker/YYYY-MM/\`, and optionally \`bugs/\`, \`review/\`, \`notes/\`. Telemetry and state never go there: they live in \`${cfg.data}\`. The active profile is the one whose repos contain the cwd; nothing in the vault is cited by artifacts that leave it.\n\n| Profile | Vault folder | Ticket | Repos |\n|---|---|---|---|\n${rows.join("\n")}\n`);
  const agentsMd = parts.join("\n");
  written.add("AGENTS.md");
  writeIfChanged(path.join(out, "AGENTS.md"), agentsMd, "~/.agents/AGENTS.md");

  // MCP and hooks: union of core and profiles.
  const jsonParts = (file) => sources.map((s) => ({ name: s.name, obj: JSON.parse(resolveText(read(path.join(s.dir, file)) ?? "{}", s.vars)) }));
  written.add("mcp.json"); written.add("hooks.json");
  writeIfChanged(path.join(out, "mcp.json"), JSON.stringify(mergeJson(jsonParts("mcp.json"), "mcpServers", "mcp.json"), null, 2) + "\n", "~/.agents/mcp.json");
  // hooks.json carries two blocks: `hooks` (Claude Code and Codex format) and `antigravity`.
  const hookParts = jsonParts("hooks.json");
  const hooksOut = { ...mergeJson(hookParts, "hooks", "hooks.json"), antigravity: mergeJson(hookParts.map((p) => ({ ...p, obj: { hooks: p.obj.antigravity } })), "hooks", "hooks.json").hooks };
  writeIfChanged(path.join(out, "hooks.json"), JSON.stringify(hooksOut, null, 2) + "\n", "~/.agents/hooks.json");

  // Folders that are used in place, not composed.
  const links = { hooks: path.join(core, "hooks"), eval: path.join(core, "eval"), usage: path.join(core, "usage"), scripts: path.join(core, "scripts"), memory: path.join(cfg.dir, "memory") };
  for (const [name, target] of Object.entries(links)) { written.add(name); linkDir(target, path.join(out, name), `~/.agents/${name}`); }

  // Remove what this composition generated before and no longer does.
  const manifestFile = path.join(out, ".reargentics-manifest.json");
  const before = JSON.parse(read(manifestFile) ?? "[]");
  for (const rel of before) if (!written.has(rel) && !Object.keys(links).includes(rel)) removePath(path.join(out, rel), `~/.agents/${rel}`);
  // Folders left empty by those removals go too.
  if (!CHECK) for (const rel of before) {
    for (let d = path.dirname(path.join(out, rel)); d.startsWith(out) && d !== out; d = path.dirname(d)) {
      if (!fs.existsSync(d) || fs.readdirSync(d).length) break;
      fs.rmdirSync(d);
    }
  }
  const list = [...written].filter((r) => !Object.keys(links).includes(r)).sort();
  writeIfChanged(manifestFile, JSON.stringify(list, null, 2) + "\n", "~/.agents/.reargentics-manifest.json");

  // Guards: nothing unresolved, and the core never names a profile's private terms.
  if (/\{\{[a-z.]+\}\}/.test(agentsMd)) drift.push("~/.agents/AGENTS.md tiene marcadores sin resolver");
  const terms = [...new Set([...cfg.active, ...cfg.active.map((id) => cfg.profiles[id].main), ...(cfg.privateTerms ?? [])])].filter((t) => t !== "personal");
  const re = new RegExp(`\\b(${terms.map(escapeRe).join("|")})\\b`, "i");
  for (const f of tracked) {
    const t = read(path.join(core, f));
    if (t !== null && re.test(t)) drift.push(`el núcleo nombra un término privado (${t.match(re)[0]}): ${f}`);
  }
}

// ---------- modo usuario ----------

const BLOCK_START = "# >>> agents-sync: generado desde ~/.agents/mcp.json. No editar este bloque.";
const BLOCK_END = "# <<< agents-sync";

function linkDir(target, link, label) {
  let st = null;
  try { st = fs.lstatSync(link); } catch {}
  if (st?.isSymbolicLink()) {
    if (path.resolve(fs.readlinkSync(link)) === path.resolve(target)) return;
    if (CHECK) return drift.push(`enlace a otro destino: ${label}`);
    fs.unlinkSync(link);
  } else if (st) {
    return warnings.push(`existe como carpeta real, no se toca: ${label}`);
  }
  if (CHECK) return drift.push(`falta enlace: ${label}`);
  fs.mkdirSync(path.dirname(link), { recursive: true });
  fs.symlinkSync(target, link, "junction");
  log(`  enlace   ${label} -> ${target}`);
}

function syncHome(home) {
  const src = path.join(home, ".agents");
  const claude = path.join(home, ".claude");
  const codex = path.join(home, ".codex");
  log(`usuario: ${src}`);

  // Antigravity (y Gemini CLI) viven en ~/.gemini; si no está instalado, no se crea nada.
  const gemini = path.join(home, ".gemini");
  const agy = fs.existsSync(gemini) ? path.join(gemini, "config") : null;

  // Instrucciones globales: Claude las importa (@~/.agents/AGENTS.md); Codex y Antigravity
  // necesitan el archivo. Para Antigravity va un solo archivo: lee GEMINI.md y AGENTS.md de
  // ~/.gemini y, si son copias distintas, carga las dos. GEMINI.md lo lee también Gemini CLI.
  const instructions = read(path.join(src, "AGENTS.md"));
  if (instructions !== null) {
    const generated = `<!-- Generado desde ~/.agents/AGENTS.md por sync-agents --home. Editá el original. -->\n\n${instructions}`;
    writeIfChanged(path.join(codex, "AGENTS.md"), generated, "~/.codex/AGENTS.md");
    if (agy) {
      writeIfChanged(path.join(gemini, "GEMINI.md"), generated, "~/.gemini/GEMINI.md");
      checkRuleSize(generated, "~/.agents/AGENTS.md");
    }
  }

  const skipped = [];
  for (const e of listDir(path.join(src, "skills"))) {
    if (!e.isDirectory()) continue;
    // Sin descripción el modelo no sabe cuándo usarla: no se publica, se avisa.
    const fm = parseFrontmatter(read(path.join(src, "skills", e.name, "SKILL.md")) ?? "");
    const desc = fm?.meta.description ?? "";
    if (!desc || desc === "(no description)") { skipped.push(e.name); warnings.push(`skill sin descripción, no se enlaza: ~/.agents/skills/${e.name}`); continue; }
    linkDir(path.join(src, "skills", e.name), path.join(claude, "skills", e.name), `~/.claude/skills/${e.name}`);
  }
  // Antigravity no sigue los enlaces de ~/.gemini/config/skills/: se le declara la carpeta
  // fuente en skills.json, con las mismas exclusiones. La ruta va absoluta: ahí no expande `~`.
  if (agy) {
    const abs = path.join(src, "skills").replace(/\\/g, "/");
    const decl = { entries: [{ path: abs, ...(skipped.length ? { exclude: skipped } : {}) }] };
    writeIfChanged(path.join(agy, "skills.json"), JSON.stringify(decl, null, 2) + "\n", "~/.gemini/config/skills.json");
  }

  const agentsDir = path.join(src, "agents");
  if (fs.existsSync(agentsDir)) {
    const agents = loadAgents(agentsDir, "~/.agents/agents");
    syncClaudeAgents(agents, path.join(claude, "agents"), "~/.claude/agents");
    syncCodexAgents(agents, path.join(codex, "agents"), "~/.agents/agents", "~/.codex/agents");
    // Antigravity entiende la fuente tal cual.
    if (agy) linkDir(agentsDir, path.join(agy, "agents"), "~/.gemini/config/agents");
  }

  const mcpFile = read(path.join(src, "mcp.json"));
  // Antigravity usa el mismo formato que la fuente; el archivo es entero de este script.
  if (mcpFile !== null && agy) writeIfChanged(path.join(agy, "mcp_config.json"), mcpFile, "~/.gemini/config/mcp_config.json");
  if (mcpFile !== null) {
    const cfgPath = path.join(codex, "config.toml");
    const cfg = read(cfgPath) ?? "";
    const block = `${BLOCK_START}\n${mcpToToml(JSON.parse(mcpFile).mcpServers ?? {})}${BLOCK_END}\n`;
    const re = new RegExp(`${escapeRe(BLOCK_START)}[\\s\\S]*?${escapeRe(BLOCK_END)}\\n?`);
    const next = re.test(cfg) ? cfg.replace(re, block) : `${cfg.replace(/\s*$/, "\n\n")}${block}`;
    writeIfChanged(cfgPath, next, "~/.codex/config.toml (bloque agents-sync)");
  }
}

const escapeRe = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

// ---------- hooks compartidos (Antigravity) ----------
// Antigravity tiene otros eventos y otro payload (camelCase, sin SessionEnd ni subagentes): la
// sección "antigravity" de ~/.agents/hooks.json los declara ya envueltos en agy-hook, que traduce
// al contrato común. Van bajo el nombre "agents-sync" en ~/.gemini/config/hooks.json, al lado de
// los de Orca, que no se tocan.

function syncAntigravityHooks(home) {
  const canon = read(path.join(home, ".agents", "hooks.json"));
  const file = path.join(home, ".gemini", "config", "hooks.json");
  if (canon === null || !fs.existsSync(path.dirname(file))) return;
  const want = JSON.parse(canon).antigravity;
  if (!want) return;
  const cur = JSON.parse(read(file) ?? "{}");
  cur["agents-sync"] = want;
  writeIfChanged(file, JSON.stringify(cur, null, 2) + "\n", "~/.gemini/config/hooks.json (agents-sync)");
}

// ---------- hooks compartidos (Codex) ----------
// ~/.agents/hooks.json usa el formato de hooks de Claude Code, que Codex también acepta. Se
// agregan a ~/.codex/hooks.json sin tocar los que ya están (Orca escribe los suyos ahí) y se
// marcan como confiables: Codex ignora en silencio los hooks que no tienen trusted_hash.

// Agrega a cur.hooks los hooks de want que falten, sin tocar los que ya están. Dos comandos son
// el mismo aunque uno tenga la ruta entre comillas (así los escribe Claude Code a mano). El
// matcher no se compara a propósito: si un hook ya está con un matcher propio (por ejemplo
// `startup` en vez de todo SessionStart), es una elección local y se respeta.
const sameCommand = (a, b) => a.replace(/"/g, "") === b.replace(/"/g, "");
// Hooks this tool installed in earlier layouts (or installs now). One of them that is no longer
// wanted is removed, so moving a binary does not leave the old command running twice.
const MANAGED_HOOKS = (home) => [
  path.join(home, ".agents", "hooks"), path.join(home, ".claude", "journal"), path.join(home, ".claude", "time-tracking"),
  path.join(home, ".claude", "learning"), path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "bin"),
].map((p) => p.replace(/\\/g, "/").toLowerCase());
const isManaged = (cmd, home) => MANAGED_HOOKS(home).some((p) => cmd.replace(/"/g, "").replace(/\\/g, "/").toLowerCase().includes(p));

function dropStaleHooks(cur, commands, home, skip = () => false) {
  for (const [event, groups] of Object.entries(cur.hooks ?? {})) {
    for (const g of groups) g.hooks = g.hooks.filter((h) => !isManaged(h.command ?? "", home) || skip(h.command, event) || [...commands].some((c) => sameCommand(c, h.command)));
    cur.hooks[event] = groups.filter((g) => g.hooks.length);
  }
}

function mergeHooks(cur, want, skip = () => false) {
  cur.hooks ??= {};
  const commands = new Set();
  for (const [event, groups] of Object.entries(want)) {
    cur.hooks[event] ??= [];
    for (const g of groups) for (const h of g.hooks) {
      if (skip(h.command, event)) continue;
      commands.add(h.command);
      const present = cur.hooks[event].some((cg) => cg.hooks.some((ch) => sameCommand(ch.command, h.command)));
      if (!present) cur.hooks[event].push({ ...(g.matcher ? { matcher: g.matcher } : {}), hooks: [h] });
    }
  }
  return commands;
}

// ---------- hooks compartidos (Claude Code) ----------
// Claude Code lee los hooks de settings.json: el de ~/.claude y, en las sesiones que lanza Orca,
// el del perfil propio de Orca (%APPDATA%/orca/claude-profiles/<id>/home), que es otra copia. Se
// agregan los que falten en todos; los demás hooks y settings de cada archivo no se tocan.

function syncClaudeHooks(home) {
  const canon = read(path.join(home, ".agents", "hooks.json"));
  if (canon === null) return;
  const want = JSON.parse(canon).hooks ?? {};
  const files = [[path.join(home, ".claude", "settings.json"), "~/.claude/settings.json"]];
  const profiles = path.join(process.env.APPDATA ?? path.join(home, "AppData", "Roaming"), "orca", "claude-profiles");
  for (const e of listDir(profiles)) {
    const f = path.join(profiles, e.name, "home", "settings.json");
    if (e.isDirectory() && fs.existsSync(f)) files.push([f, `perfil Orca ${e.name}/settings.json`]);
  }
  for (const [file, label] of files) {
    const text = read(file);
    if (text === null) continue;
    let cur;
    try { cur = JSON.parse(text); } catch { warnings.push(`${label} no es JSON válido, no se tocan sus hooks`); continue; }
    // memory-context inyecta la memoria en Codex y Antigravity; Claude Code la carga solo. El
    // journal en PostToolUse es el reemplazo de Codex para PostToolUseFailure, que Claude sí tiene.
    const skip = (cmd, event) => cmd.includes("memory-context") || (event === "PostToolUse" && cmd.includes("journal.exe"));
    dropStaleHooks(cur, mergeHooks(cur, want, skip), home);
    writeIfChanged(file, JSON.stringify(cur, null, 2) + "\n", `${label} (hooks)`);
  }
}

async function syncCodexHooks(home) {
  const canon = read(path.join(home, ".agents", "hooks.json"));
  if (canon === null) return;
  const want = JSON.parse(canon).hooks ?? {};
  const file = path.join(home, ".codex", "hooks.json");
  const cur = JSON.parse(read(file) ?? '{"hooks":{}}');
  const commands = mergeHooks(cur, want);
  dropStaleHooks(cur, commands, home);
  writeIfChanged(file, JSON.stringify(cur, null, 2) + "\n", "~/.codex/hooks.json");
  if (!commands.size) return;

  let server;
  try { server = await codexAppServer(); } catch (e) { return warnings.push(`no pude hablar con codex app-server para confiar hooks: ${e.message}`); }
  try {
    const list = async () => flattenHooks((await server.request("hooks/list", { cwds: [home] })).result)
      .filter((h) => commands.has(h.command));
    const untrusted = (await list()).filter((h) => h.trustStatus !== "trusted");
    if (!untrusted.length) return;
    if (CHECK) return drift.push(`hooks de Codex sin confiar: ${untrusted.map((h) => h.key).join(", ")}`);
    const value = Object.fromEntries(untrusted.map((h) => [h.key, { trusted_hash: h.currentHash }]));
    const w = await server.request("config/batchWrite", { edits: [{ keyPath: "hooks.state", value, mergeStrategy: "upsert" }], reloadUserConfig: true });
    if (w.error) return warnings.push(`codex no aceptó la confianza de hooks: ${JSON.stringify(w.error)}`);
    const still = (await list()).filter((h) => h.trustStatus !== "trusted");
    if (still.length) warnings.push(`hooks de Codex que siguen sin confiar: ${still.map((h) => h.key).join(", ")}`);
    else log(`  confiados ${untrusted.length} hooks de Codex`);
  } finally { server.close(); }
}

// Cliente mínimo del app-server de Codex (JSON-RPC por stdio), el mismo canal que usa Orca.
async function codexAppServer() {
  const { spawn } = await import("node:child_process");
  const readline = await import("node:readline");
  const child = spawn("codex", ["app-server"], { stdio: ["pipe", "pipe", "ignore"], shell: process.platform === "win32" });
  const pending = new Map();
  let id = 0;
  readline.createInterface({ input: child.stdout }).on("line", (line) => {
    try { const m = JSON.parse(line); pending.get(m.id)?.(m); pending.delete(m.id); } catch {}
  });
  const send = (msg) => child.stdin.write(JSON.stringify({ jsonrpc: "2.0", ...msg }) + "\n");
  const request = (method, params) => new Promise((resolve, reject) => {
    const n = ++id;
    const t = setTimeout(() => reject(new Error(`${method}: sin respuesta`)), 30000);
    pending.set(n, (m) => { clearTimeout(t); resolve(m); });
    send({ id: n, method, params });
  });
  const init = await request("initialize", { clientInfo: { name: "agents-sync", title: "agents-sync", version: "1.0.0" } });
  if (init.error) throw new Error(JSON.stringify(init.error));
  send({ method: "initialized", params: {} });
  return { request, close: () => child.kill() };
}

function flattenHooks(v, out = []) {
  if (Array.isArray(v)) v.forEach((x) => flattenHooks(x, out));
  else if (v && typeof v === "object") {
    if (typeof v.key === "string" && "command" in v) out.push(v);
    else Object.values(v).forEach((x) => flattenHooks(x, out));
  }
  return out;
}

// ---------- main ----------

if (HOME) {
  compose(os.homedir());
  syncHome(os.homedir());
  syncAntigravityHooks(os.homedir());
  syncClaudeHooks(os.homedir());
  await syncCodexHooks(os.homedir());
} else if (REPO) syncRepo(path.resolve(REPO));
else {
  console.error("uso: sync-agents.mjs --home | --repo <ruta> [--check]");
  process.exit(2);
}

if (warnings.length) console.error(warnings.map((w) => `  aviso: ${w}`).join("\n"));
if (drift.length) {
  console.error(drift.map((d) => `  ${d}`).join("\n"));
  if (CHECK) {
    console.error(`\n${drift.length} diferencia(s). Corré node scripts/sync-agents.mjs ${HOME ? "--home" : `--repo ${REPO}`}.`);
    process.exit(1);
  }
}
log(CHECK ? "ok: todo sincronizado" : "listo");
