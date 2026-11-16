// Machine configuration: where the vault, the data directory and each profile's resolver workflow
// live. Everything comes from `$REARGENTICS_HOME/config.json` (default `~/.reargentics/config.json`);
// nothing about a person or a company is hardcoded here.
const fs = require('fs');
const os = require('os');
const path = require('path');

const userHome = () => process.env.USERPROFILE || process.env.HOME || os.homedir();
const expand = (p) => (p || '').replace(/^~(?=[\\/]|$)/, userHome());
const slash = (p) => p.replace(/\\/g, '/').replace(/\/+$/, '');

function homeDir(env = process.env) {
  return env.REARGENTICS_HOME ? expand(env.REARGENTICS_HOME) : path.join(userHome(), '.reargentics');
}

function loadConfig(env = process.env) {
  const file = path.join(homeDir(env), 'config.json');
  let text;
  try {
    text = fs.readFileSync(file, 'utf8');
  } catch {
    throw new Error(`No configuration found: ${file} does not exist.`);
  }
  try {
    return { ...JSON.parse(text), file };
  } catch (e) {
    throw new Error(`${file} is not valid JSON: ${e.message}`);
  }
}

// `~/code/**` matches the folder and everything below it; `*` stays inside a path segment.
function globToRegExp(glob) {
  const g = slash(expand(glob));
  const body = g
    .split('**')
    .map((part) => part.split('*').map((s) => s.replace(/[.+?^${}()|[\]\\]/g, '\\$&')).join('[^/]*'))
    .join('.*');
  return new RegExp(`^${body.replace(/\/\.\*$/, '(?:/.*)?')}$`, process.platform === 'win32' ? 'i' : '');
}

const matchesCwd = (profile, cwd) => (profile.repos || []).some((g) => globToRegExp(g).test(slash(cwd)));

function matchesTicket(profile, key) {
  if (!profile.ticketPattern) return false;
  try {
    return new RegExp(`^(?:${profile.ticketPattern})$`).test(key);
  } catch {
    return false;
  }
}

// The profile of a ticket: `--profile`, else the first active profile whose ticketPattern matches
// the key, else the one whose `repos` globs match the cwd.
function resolveProfile(config, { key, profile, cwd = process.cwd() } = {}) {
  const profiles = config.profiles || {};
  if (profile) {
    if (!profiles[profile]) throw new Error(`Unknown profile "${profile}". Known: ${Object.keys(profiles).join(', ') || 'none'}.`);
    return profile;
  }
  const active = (config.active || Object.keys(profiles)).filter((id) => profiles[id]);
  const found = (key && active.find((id) => matchesTicket(profiles[id], key))) || active.find((id) => matchesCwd(profiles[id], cwd));
  if (!found) throw new Error(`No profile matches ${key ? `ticket ${key} or ` : ''}the current folder. Pass --profile <id>.`);
  return found;
}

function vaultRoot(config, id) {
  const root = config.profiles?.[id]?.vault?.root || config.vault?.root;
  if (!root) throw new Error(`Profile "${id}" has no vault root: set vault.root in config.json.`);
  return expand(root);
}

// Resolves everything the viewer needs for one profile. Explicit overrides win over the config
// (used by the tests and by `--backlog` / `--workflow` / `--data`).
function resolveContext({ key, profile, cwd, env = process.env, backlog, workflow, data } = {}) {
  let config = null;
  let id = profile || null;
  try {
    config = loadConfig(env);
    id = resolveProfile(config, { key, profile, cwd });
  } catch (e) {
    if (!(backlog && workflow)) throw e;
  }
  const p = config?.profiles?.[id] || {};
  const base = config && id ? path.join(vaultRoot(config, id), p.main || id) : null;
  const placeholders = (s) =>
    expand(s)
      .replace(/\{\{vault\.config\}\}/g, base ? path.join(base, 'config') : '')
      .replace(/\{\{vault\.backlog\}\}/g, base ? path.join(base, 'backlog') : '')
      .replace(/\{\{home\}\}/g, userHome());
  const workflowRaw = workflow || p.resolver?.workflow;
  if (!backlog && !base) throw new Error('No backlog: set the profile vault in config.json or pass --backlog.');
  if (!workflowRaw) throw new Error(`Profile "${id}" has no resolver.workflow in config.json: pass --workflow <folder>.`);
  return {
    profile: id,
    backlog: backlog ? expand(backlog) : path.join(base, 'backlog'),
    workflow: path.resolve(placeholders(workflowRaw)),
    data: expand(data || config?.data || path.join(homeDir(env), 'data')),
  };
}

const stateDir = (env = process.env) => (env.RESOLVER_VIEW_DIR ? expand(env.RESOLVER_VIEW_DIR) : path.join(homeDir(env), 'state', 'resolver-view'));

module.exports = { homeDir, loadConfig, resolveProfile, resolveContext, stateDir, expand, globToRegExp };
