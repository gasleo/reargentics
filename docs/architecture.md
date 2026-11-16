# Architecture

reargentics is the shared layer under coding agents (Claude Code, Codex, Antigravity): a single source of instructions, skills, subagents, MCP servers and hooks, synced into each agent's own format, plus the tools that record and measure the work. It is agnostic to the person, the company and the agent: everything specific to someone lives in private profiles and in their vault.

## Parts

| Part | What it is | Where | Versioned |
|---|---|---|---|
| **Core** | Sync, hooks, Go tools (`journal`, `time`, `usage`, `learning`, `statusline`), evals, generic rules and skills, this design | this repo | yes, public; no one's data |
| **Machine config** | Vault root, data directory, active profiles | `~/.reargentics/config.json` | no |
| **Profile** | Rules, skills, subagents, MCP, hooks and memory of a person or a company | `~/.reargentics/profiles/<profile>/` | private git per profile |
| **Vault** | Documents for people: tickets, PRDs, plans, reports | `<vault>/<profile>/` | the vault's git |
| **Data** | Telemetry and state for machines | `~/.reargentics/data/`, `~/.reargentics/state/` | no |
| **Composed output** | Core + active profiles, resolved | `~/.agents/` | no (regenerated) |

Classification rule: if a person opens it to read or decide, it is a document and goes to the vault; if only a tool reads it, it is data and goes to `data/`; if it changes how an agent behaves, it belongs to the core or a profile.

## Machine config

```json
{
  "schema": 1,
  "vault": { "root": "~/notes", "format": "obsidian" },
  "data": "~/.reargentics/data",
  "profiles": {
    "personal": { "main": "personal" },
    "acme": {
      "main": "acme",
      "ticketPattern": "ABC-\\d+",
      "repos": ["~/code/acme/**"],
      "vault": { "root": "~/notes" }
    }
  },
  "active": ["personal", "acme"]
}
```

- A profile may use its own vault root: if a company requires isolation, its vault is a separate repo and no code changes.
- A session's active profile comes from the `repos` map (by cwd) or `--profile`; never from the ticket format.
- `sync --check` validates: config present, roots exist and are writable, `ticketPattern` compiles, no two profiles share a root and folder, no unresolved placeholders, and the core contains no active profile names.

## Vault

```
<vault>/<profile.main>/
  backlog/<TICKET>/          PRD, plans, RESUME.md, assets/, db/
    resolver/                NN-<slug>.json, history/, journal.jsonl (flow events)
  bugs/                      optional: investigations without a ticket
  review/                    optional: reviews without a ticket
  notes/                     optional: work without a ticket
  config/                    the profile's process and conventions
  timetracker/YYYY-MM/       generated time reports
```

- Optional folders are created on first use.
- With format `obsidian`: Markdown without hard wraps, attachments next to the note (`assets/`).
- Nothing in the vault is cited by artifacts that leave it (PRs, tickets, repo docs): the content is inlined.
- Skills do not build paths: they use placeholders the sync resolves (`{{vault.backlog}}`, `{{vault.config}}`, `{{vault.timetracker}}`, …); the agent fills in `{ticket}`.

## Data

```
~/.reargentics/
  data/<profile>/diagnostics/<run>.jsonl   agent events of one run
  data/<profile>/time/events-YYYY-MM.jsonl, topics.jsonl
  data/commits/  data/usage/  data/learning/
  state/active/<session_id>.json           session pointer to the run in progress
```

Never in the vault or in git: it holds truncated prompts, paths and branches from several profiles. Binaries never write next to themselves, so they can be replaced on update.

## Journal

One journal per ticket run, split by audience:

| Events | Destination | Why |
|---|---|---|
| Flow: `run.*`, `step.*`, `gate.*`, `action.*`, `contract.write`, `note` | `<vault>/<profile>/backlog/<TICKET>/resolver/journal.jsonl` | The ticket's decision record: without it a run cannot be resumed or audited, and it travels with the folder |
| Diagnostics: `agent.*`, `tool.*`, `session.*` | `data/<profile>/diagnostics/<run>.jsonl` | High volume (half of the measured events), feeds cross-ticket metrics, rotated |

- Paths inside events and pointers are relative to the profile; absolute paths are derived on read, so moving the vault breaks nothing.
- The flow journal is committed at milestones, not per event.
- Cross-ticket queries (cost per model, rework per step) scan the files; an index, if ever needed, is derived and rebuildable.

## Composition

`sync-agents.mjs` builds `~/.agents` from the core plus the active profiles, then distributes it to each agent:

- `AGENTS.md` = the core's `AGENTS.base.md` + each profile's `profile.md` + a generated "Vault" section with resolved paths.
- `skills/`, `agents/`, `mcp.json`, `hooks.json`: union of core and profiles; a duplicated name is an error.
- Placeholders: `{{home}}`, `{{reargentics}}`, `{{data}}`, `{{vault.*}}`.
- A team repo that versions only one agent's config is adapted for the others in the local clone with `--repo <path>`, excluded in `.git/info/exclude`.

## Models, effort and orchestration

Three layers, each in one place: the runtime (model, effort, tools, MCP) is enforced in settings, orchestrator flags and frontmatter; policy (when to delegate, what to confirm) in `AGENTS.base.md`; each agent's role and limits in its definition.

- Direct by default; a subagent when it isolates context, parallelizes, or runs on a cheaper model with a closed brief; a worker of another agent only when another agent or worktree is needed.
- Effort is a runtime parameter, not a prompt instruction.
- Subagent output is bounded; large output goes to disk and comes back as a path.
- Verification stays with the orchestrator.

The dominant cost is context re-reading (over 95 % of tokens are cache reads), so every KB of fixed context is multiplied by the number of calls: what is not always needed goes to `docs/` and is referenced by path.

## Measurement

`usage` measures tokens per agent, model and task type from the transcripts. The metric is cost per finished task, including rework (rejected gates, retries of the same step, from the flow journal).

## Health

Hooks stay silent, but every error they swallow leaves a line in `state/hook-errors.jsonl` (`internal/hookerr`). `bin/doctor.exe` checks the config, the vault folders of each active profile, that `data/` and `state/` are writable, the binaries, and summarizes the hook errors of the last 7 days per tool; it exits non-zero on any FAIL.

## Known risks

- Concurrent `O_APPEND` writes on Windows are untested: add a concurrency test and incomplete-line recovery.
- The session pointer's `.tmp` has a fixed name: collision if two processes share a session.
- Vault migrations break links and paths: inventory and a resume test before moving anything.

## Non-goals

A database as source of truth, a single global journal, a daemon, syncing `data/` across machines, multi-level profile inheritance, an MCP gateway, automatic commits of telemetry.
