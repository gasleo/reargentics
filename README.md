# reargentics

reargentics is the shared layer under coding agents (Claude Code, Codex, Antigravity): a single source of instructions, skills, subagents, MCP servers and hooks, synced into each agent's own format, plus the tools that record and measure the work. It is agnostic to the person, the company and the agent: everything specific to someone lives in private profiles and in their vault.

## Parts

| Part | What it is |
|---|---|
| **Core** | This repo: sync script, hooks, Go tools, evals, generic rules and skills |
| **Machine config** | `~/.reargentics/config.json`: vault root, data directory, active profiles |
| **Profiles** | `~/.reargentics/profiles/<profile>/`: rules, skills, subagents, MCP, hooks, memory and eval cases of a person or a company, kept in a private git per profile |
| **Vault** | Documents for people (tickets, PRDs, plans, reports), one folder per profile |
| **Data** | Telemetry and state for machines, under `~/.reargentics/data/` and `~/.reargentics/state/` |
| **Composed output** | `~/.agents/`: core plus active profiles, resolved and regenerated; never edited by hand |

The design is in `docs/architecture.md`.

## Repository layout

| Path | What it is |
|---|---|
| `AGENTS.base.md` | Generic global instructions that every composed `AGENTS.md` starts from |
| `docs/` | Reference detail cited by path from the instructions |
| `skills/` | Generic skills: `learn`, `distill`, `relay`, `slideshow` |
| `cmd/<tool>/` | Go tools and hooks (`journal`, `topic`, `timereport`, `commits`, `usage`, `statusline`, `memory-context`, `agy-hook`, `bash-guard`, ...) |
| `eval/` | Parity tests across agents; generic cases in `eval/cases.mjs`, profile cases in each profile |
| `scripts/` | `sync-agents.mjs` and `build.sh` |

## Install

`~/.agents` is generated, not linked: the sync composes the core and the active profiles into it and distributes the result to each agent.

```bash
git clone <this repo> && cd reargentics
scripts/build.sh                                  # builds the Go tools into bin/
node scripts/sync-agents.mjs --home               # composes ~/.agents and syncs ~/.claude, ~/.codex, ~/.gemini
node scripts/sync-agents.mjs --check              # fails if anything is stale or a source breaks an agent
```

Create `~/.reargentics/config.json` first (see `docs/architecture.md` for the schema) with at least a vault root and one profile.

Add `bin/` to your user `PATH` so the tools run from any directory (on Windows: `[Environment]::SetEnvironmentVariable('Path', [Environment]::GetEnvironmentVariable('Path','User') + ';<repo>\bin', 'User')`, then open a new terminal). `doctor` warns when it is missing. For example, `step log ABC-123 --follow` shows live what the worker of a resolver step is doing, and `step log` alone shows the latest worker run of any ticket.

## Build

`scripts/build.sh` compiles every `cmd/<name>` into `bin/<name>.exe` with `go build -trimpath -ldflags "-s -w"`. Binaries are not versioned.

## Team repos: the `--repo` overlay

A team repo that versions the configuration of only one agent is adapted for the others in the local clone, without touching what the team commits:

```bash
node scripts/sync-agents.mjs --repo <path>
```

It generates what Codex and Antigravity read, excluded in the clone's `.git/info/exclude`; nothing about it is committed or mentioned in that repo.

## Parity across agents

```bash
node eval/run.mjs --repo <dir>        # the same cases in a fresh session of each agent
node eval/handoff.mjs --repo <dir>    # continuing a conversation across agents with the relay skill
```

The cases come from `eval/cases.mjs` plus the `eval/cases.mjs` of every active profile. They take about 15 minutes.

## License

MIT. See `LICENSE`.
