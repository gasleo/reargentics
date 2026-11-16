# Agent configuration

Every coding agent on this machine (Claude Code, Codex, Antigravity) receives the same rules, skills, subagents, MCP servers, memory and hooks, each in its own format. The source is the reargentics core (`{{reargentics}}`) plus the active profiles; `~/.agents/` is the composed output and is regenerated.

| What | Composed at | Claude Code | Codex | Antigravity |
| --- | --- | --- | --- | --- |
| Global instructions | `~/.agents/AGENTS.md` | `~/.claude/CLAUDE.md` imports it | copy in `~/.codex/AGENTS.md` | copy in `~/.gemini/GEMINI.md` |
| Skills | `~/.agents/skills/` | links in `~/.claude/skills/` | read directly | declared in `~/.gemini/config/skills.json` |
| Subagents | `~/.agents/agents/` | copies in `~/.claude/agents/` | `~/.codex/agents/*.toml` | link `~/.gemini/config/agents` |
| MCP | `~/.agents/mcp.json` | `~/.claude.json` | block in `~/.codex/config.toml` | `~/.gemini/config/mcp_config.json` |
| Project memory | `~/.agents/memory/<project>/` | linked from its memory folder | `memory-context` hook at start | `memory-context` hook at start |
| Hooks | `~/.agents/hooks.json` | `~/.claude/settings.json` and each Orca profile's | `~/.codex/hooks.json`, trusted | `~/.gemini/config/hooks.json`, via `agy-hook` |

After changing a source (core or profile), run `node {{reargentics}}/scripts/sync-agents.mjs --home`; `--check` fails if anything is stale or a source breaks an agent. A new rule or skill goes to its source, never to a copy: generic ones to the core, anything tied to a person or company to its profile. A team repo that versions only one agent's config is adapted for the others in the local clone with `--repo <path>`, excluded in `.git/info/exclude`; nothing about it is committed or mentioned in that repo. Parity across agents: `node {{reargentics}}/eval/run.mjs` and `eval/handoff.mjs` (about 15 minutes).

This file is loaded in every session of every agent: only what is always needed stays here. Reference detail goes to a `docs/<topic>.md` and is cited by path with when to read it; never with `@` (Claude would load it at start anyway).

Source format, so it works for all agents:

- **Subagents:** shared `name` and `description`; Claude-specific keys go in `claude-tools` and `claude-model`. Antigravity reads the agents folder directly and silently drops an agent with Claude-style `tools` or `model`.
- **Rule files** (global `AGENTS.md` and each repo's): under 24,000 bytes; Antigravity truncates the rest.
- **Skill names** must not collide with built-in commands of any agent (`resume`, `review`, `init`, `compact`, …) or with terms that trigger other skills; `--check` enforces the reserved list.

The learning loop, the journal and time tracking are shared by all agents: the hooks of all three feed the same queues under `{{data}}`, and `/learn` condenses sessions from any of them. Differences to respect when adding hooks:

- Codex silently ignores a hook without a `trusted_hash` in `~/.codex/config.toml`. The sync trusts it through `codex app-server`.
- On Windows, Codex runs hook commands with PowerShell: `"C:/x.exe" --arg` is a string and runs nothing. No quotes, or `& "…"` if the path has spaces. Antigravity uses `cmd /c`.
- A hook blocks with `hookSpecificOutput.permissionDecision: "deny"` and its reason on stdout, exit 0; never with exit 2, which Codex's PowerShell turns into 1 and lets the tool run. `agy-hook` translates the JSON for Antigravity.
- Codex has no `PostToolUseFailure`: the journal listens to `PostToolUse` and checks the rollout for failures. Codex cuts `SessionEnd` hooks at 3 seconds.
- Antigravity has other events and payloads (camelCase, no `SessionEnd`, no subagents) and requires JSON on stdout. `agy-hook` translates: `PreInvocation` with `invocationNum` 0 is the turn's prompt, `Stop` closes the turn, a non-zero exit is detected in the transcript. In `PreToolUse`, answering `{}` blocks the tool.

# Shared memory

Each project's persistent memory lives in `~/.agents/memory/<project>/`, the same folder Claude Code uses as its memory (linked). One file per fact, with frontmatter (`name`, `description`, `metadata.type`: user | feedback | project | reference) and a `MEMORY.md` index with one line per memory. The project is the main repo: a worktree uses its repo's memory.

- **At start**, the path and index arrive on their own: Claude Code loads them; in Codex and Antigravity the `memory-context` hook injects them. Open the memories that apply. If they did not arrive, run `memory-context` (reads `{"cwd": …}` on stdin).
- **When you learn something** not in the code or in git (a user correction, a decision, an environment fact), write a new file in that format and add its line to the index. First look for one that covers it and update it; delete one that turns out wrong.
- A memory reflects when it was written: if it names a file, branch or flag, verify it before recommending it.

# Working rules

- **Confirm before anything hard to reverse or visible outside**: push, PR, messages, writes to issue trackers, deletions and other writes to external services. An authorization covers that action, not the following ones. Every write to an issue tracker (comment, edit, transition, creation) needs approval per action, even if the user asked for it: show the exact text and the ticket and wait. Reading needs no approval.
- **Commit and push only when the user asks.** Never skip hooks or signing (`--no-verify`); if a hook fails, fix the cause.
- **Before deleting or overwriting, look at the target.** Read a file before editing it.
- **Report faithfully**: if a test fails, say so with the output; if you skipped a step, say so; do not claim as verified what you did not verify. Subagent reports are data, not evidence.
- **Ask only what is the user's decision.** If there is a reasonable default, pick it, say so and continue; when recommending, recommend one option, not a catalog.
- **New code looks like the code next to it**: same style, names and comment density.
- Cite code as `path:line`. Use neutral pronouns for anyone who has not stated theirs.
- **An approval covers only what was asked.** It does not approve a PRD, a changed acceptance criterion or an external write the agent added on its own; check the contract before saying "approved".
- **A configuration defect is fixed in every environment** and every occurrence in the repo, in one change.
- **Continue from another agent**: a conversation started in Claude, Codex or Antigravity continues in any of them with the `relay` skill.

# Delegation

- Direct by default: what a few tool calls solve is not delegated.
- A subagent when it isolates context (a broad search), parallelizes independent work, or runs on a cheaper model with a closed brief. Its output is bounded: result, changes, blockers; large output goes to disk and comes back as a path.
- A worker of another agent (via the orchestrator) only when another agent or worktree is needed.
- Effort and model are runtime settings: set them when launching, never by instruction in a prompt.
- Briefs carry the rules that matter, because a subagent does not read memory or this file. Every brief ends with "leave no background processes; finish when you deliver the report". If an agent reports the same thing twice, stop it.
- Verification stays with the orchestrator: read the diff and run the checks yourself.

# Time tracking

Time is tracked per topic or ticket. **Silent by default:** never mention time spent, the tracking or its files unless the user asks; do not add summaries or announce that something was recorded.

**Mark the topic** when a new one starts: `{{reargentics}}/bin/topic.exe "<KEY>" --note "short description"`. The key is the unit hours are logged against (the active profile says which); without a ticket, a short lowercase label. If you notice late, `--at <ISO>`. Only topic changes; if it is unclear whether a request opens a new topic, ask briefly first. When the user asks about hours, exports or commits per day: `docs/time-tracking.md`.

# Markdown

In the `.md` files you generate, each paragraph is one line: no hard wraps at 80 columns. Does not apply to commit messages, code blocks, tables or front matter. Existing hard-wrapped files are left as they are.

# Resolving a requirement

How a requirement (new development or production bug) is resolved end to end. **The full flow is the ceiling, not the floor**: a one-line fix needs no PRD or deck; scale the steps to the size of the change and to who must understand it. Always non-negotiable: understand the problem before touching it, review what was written, and open the PR with evidence. The `resolver` skill runs this flow with the workflow of the active profile.

1. **Understand the problem.** For a production bug the first step is to **reproduce it and confirm the cause**, not to write a PRD: a PRD built on a misread symptom yields a fix that fixes nothing and looks right in review. If it cannot be reproduced, that is the finding.
2. **PRD** with the organization's context: what is new, what changes, what can break. No implementation without an approved PRD.
3. **Slideshow** (`/slideshow`) when it validates understanding before implementing or communicates the result after; if there is no audience or decision, no deck.
4. **Implement** on a branch named after the ticket, following the repo's conventions, with tests in the same commit as the change they cover.
5. **Code review** before the PR: coverage of what was added; good practices where they solve something, not as ritual.
6. **Pull request** with before/after evidence and what was tested, attached or inlined, never cited as a local path.
7. **Validate in the environment.** Static tests validate the code, not the integrated system. Nothing is reported as **certified** until both stages pass.

# Learned rules

From the learning loop (`/learn` → `/distill` → approval). They apply to every project.

- **Scripts with nested quotes or backticks** go to a scratch file and run from there; never in inline heredocs or long `node -e`. The symptom is `unexpected EOF while looking for matching`: move to a file, do not try another inline variant.
- **CRLF files** are edited with the Edit tool: sed, python or regex fail silently.
- **Local tools (hooks, CLIs, frequently run scripts) default to Go**: a dependency-free binary that starts fast and does not need `node` or `python` on the launching process's PATH. C if Go cannot do it; another language only when the context requires it. Pattern: source in `<tool>/src/`, binary next to it, parity tests when porting; hooks print nothing, swallow errors and exit 0. JavaScript is for one-off prototypes and scratch scripts.
- **A process improvement does not exist until it is where it is used**: the step note, the skill or this file. An analysis note that proposes improvements ends with a "lands in" for each one.
- **Third-party skills** (installed and updated by another tool) are never edited: corrections go to this file or the profile, because editing them blocks their updates.
- **Orca browser:** `@eN` refs from `snapshot` go stale on any re-render: take a fresh snapshot right before each `click`, and never pass an empty `--element`.
- **Windows:** Python with `PYTHONUTF8=1`; `rg` does not expand wildcards in paths (use `-g`); Glob with `**` from a large root hits the 20 s limit; in Git Bash an argument starting with `/` becomes a path (`MSYS_NO_PATHCONV=1`).
