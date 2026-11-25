# Redesign: limits by mechanism

reargentics is rebuilt from this document. It replaces the parts of `architecture.md` and `resolver.md` it contradicts; what it does not mention stays as it is (profiles, vault, data, composition, journal split).

This is one iteration of the cycle in `evolution.md`: its mechanisms are replaceable, the concept they serve is not.

## Why

Two tickets run through the resolver were measured from their transcripts (35 main sessions, 135 subagents):

| | Calls | Cache read | Cache write | Output | Context per call |
|---|--:|--:|--:|--:|--:|
| Main sessions | 3,448 | 625M | 10.6M | 1.8M | 181k average |
| Subagents | 3,672 | 418M | 17.6M | 3.1M | 114k average |

- The largest main sessions ran 450–510 calls without a cut or a compaction; context grew from 63–105k on the first call to 395–531k on the last. The engine already told the agent to cut a large session: the rule was there and was not followed.
- Every subagent starts at about 46k tokens, of which the brief is 1–2k. Several ran 100–227 calls and grew past 200k because their brief had no bound.
- Screenshots and whole files (a 30k-character PRD, a 40 KB orchestration note, entire components) were read into the main session and reread on every later call.
- Weighted by price, cost splits roughly half main session, half subagents; in both, rereading context dominates.

The lesson matches Lauren Tan's talk "All Code Is Slop (Except Mine)" (AI Engineer CODE 2026): trust comes from the environment, and a repeated correction becomes a deterministic check, not another warning in `AGENTS.md`.

## Principles

1. **Cost = calls × context per call.** Every part of the design lowers one of the two factors and measures it.
2. **A limit is a mechanism, never a sentence.** Context size, session length, large reads, images, model and effort are enforced by the engine, a schema or a hook. Prompts keep only what cannot be enforced: how to reason a step, what to ask, how to write.
3. **A block teaches.** Every block names the cause and the allowed alternative.
4. **Evidence is bound to a revision.** A check that was skipped or ran on another commit is unresolved, not passed.
5. **Measure accepted outcomes, not tokens alone.** The unit is the accepted task, with its human time and rework.

## 1. Coordinator and one worker per step

The conversation with the user is a **coordinator**. It does not read code, logs or images: it shows contracts, asks the gates' questions, launches the next step and reports.

Each step runs as a **fresh worker** launched by the engine, with only:

- the step note,
- the previous contract (and the ones the step note names),
- the common brief,
- the step's model, effort and budget from `workflow.json`,
- on a rerun, the context the coordinator passes with `step run --context <file>`: what the user brought after the contract was written (a decision, a new document in the ticket folder). Without it a rerun only revisits the repo and repeats the previous attempt; `step answer` only takes gates left `waiting`.

The worker writes its contract and ends (a claude worker returns it as the final structured output, `--json-schema` with the base contract schema, and the launcher saves it to the contract path; codex writes the file). If a gate needs the user, the worker writes the question into the contract (`gates.<id>.status: "waiting"`) and ends; the coordinator asks, records the answer and launches a new worker for the same step, which resumes from the contract.

- No step inherits the conversation of another: context starts at the base every time.
- The coordinator has its own budget (small) and the same guard; it never needs more than contracts and the status table.
- Launcher, per agent: Claude Code `claude -p` with `--model`, Codex `codex exec` with `model` and `model_reasoning_effort`, or an Orca worker when the step needs another agent or its own worktree. Antigravity coordinates but launches workers through one of the other two until it has a headless mode.
- A worker that ends without a valid contract is a failed attempt: journal `step.fail`, the coordinator shows the cause and offers to retry.

## 2. Budget per step

`workflow.json` requires, per step: `model`, `effort` and `budget: { context, calls }`. The validator rejects a package without them. The intake contract's expected change size (section 5) may raise the budget of the implementation steps within a ceiling the package sets.

A **budget hook** reads the usage of the last call from the transcript (the same parsing `usage` does for each agent):

| Threshold | Action |
|---|---|
| 80 % of `context` or `calls` | Injects: "Budget at 80 %: close the step. Write the contract with what is done and what is pending in `pending[]`." |
| 100 % | Blocks every tool except writing the contract, `journal emit` and the `StructuredOutput` tool (claude workers return the contract through it), with the same message |

A step that hits 100 % ends with `pending[]` filled; the coordinator offers to continue it in a new worker. A step that repeatedly exceeds its budget is a signal to split it, reported by `doctor`.

## Loop: implement, check, review

The fix loop between implementing and reviewing used to be driven by hand: the coordinator reran steps with long `--context` files. Now `workflow.json` may declare `loops` (`{ id, implement, review[], max_iterations }`) and `step loop` drives them; the harness decides every transition, the workers only return contracts.

- **Deterministic checks first.** The implement step declares `checks` (`{ id, cwd, run }`); the launcher runs them after each implement. A failing check is a blocker finding and sends back to implement; the review never runs on a red build. A loop with no checks is itself a blocker. An LLM reviewing without external feedback does not improve code.
- **The reviewer only emits findings** (`severity`, `where`, `issue`) and verdicts (`closed`/`open`) on the ones the implementer marks `addressed`; it does not touch code. Only blockers keep the loop going; an addressed finding the review does not close counts as open.
- **Whoever codes does not review.** A review step whose `agent` is a reader role (`explorer`, `researcher`) runs on the first installed runner (claude, codex, antigravity) whose model comes from another provider than the implementer's; the provider is the model's, not the CLI's (antigravity also serves Claude and GPT models). With no other provider installed it stays on the implementer's runner, always in a fresh worker that sees only the diff, the contracts and the checks. `review_runners` (`{ "10": "codex" }`) or `step loop --review-runner R` pins the runner instead. A pinned or fallback review on the implementer's provider is recorded as a `review.same-provider` note. A review with the `worker` role (a QA that drives a browser or local services) stays with the implementer's runner. The evidence behind the order: a second pass in the implementer's conversation is the worst reviewer; a fresh session of the same model is close to a model of another provider; one of each finds the most.
- **Reader roles do not change the repo.** A step whose `agent` starts with `explorer` or `researcher` gets a `## Role` section, and the launcher compares the repo's revision (HEAD plus a hash of the tracked diff) before and after: if it changed, the step fails with the role as the cause. Tests and builds may run; untracked and ignored files are not checked. The check is the same for every runner, because no CLI enforces read-only alone: `agy --mode plan` still writes through the shell, and a Codex `read-only` sandbox would block the tests and the journal.
- **Small context per iteration.** The launcher owns `<ticket>/resolver/loop-<id>.json` (iteration, phase, findings with ids, checks, guardrails, history); each worker gets a `## Loop` section with only the delta (open findings, failing checks as a log path plus its last 600 characters, guardrails), and from iteration 2 its own contract by path.
- **Hard stops.** `max_iterations` (default 3) and no-progress detection (the same open blockers as the previous iteration) escalate to the user, who extends (`--extend N`), waives findings (`step finding close`) or stops. User feedback becomes a finding (`step finding add`) and reopens an accepted loop.
- Journal: `note` events `loop.phase`, `loop.accepted`, `loop.escalated`, `review.same-provider`.

## 3. Read guard

Evolution of `bash-guard`; applies to the coordinator and to workers:

| Blocked | Message points to |
|---|---|
| `Read` of an image outside an agent of type `visual` | Delegate to `visual`, which returns a verdict in text |
| `Read` or `cat` of a file over N KB without `offset`/`limit` | Read a range, `grep` it, or delegate to `researcher` |
| A command whose output exceeds N KB | Rerun it with output to a file; the tool returns the path and the first lines |
| `Read` of a step note other than the current one | The previous contract is what travels |

N is set per agent type in the core and may be lowered by a profile, never raised.

## 4. Subagents with a minimal base

- The core defines the agent types: `researcher`, `implementer`, `reviewer`, `visual`. Each has a closed `tools` list and no MCP it does not need. The first task of the rebuild is to measure with `/context` what the current 46k base holds, and set a target for each type.
- A brief has a fixed structure: goal, scope (paths, repos), output file, call limit. The engine refuses to launch a subagent whose brief lacks one of them. Output comes back as a path and a summary of at most N lines.
- At most three subagents at a time, as today.

## 5. Task record (intake)

The intake contract requires, in the schema:

- the user-visible behavior that changes;
- one acceptance example and one failure example;
- affected modules and expected size of the change;
- the commands to reproduce the problem (or the reason it cannot be reproduced, which is a finding).

Scenarios for testing come from this record and from the actual change, not from an exhaustive suite applied to every patch.

## 6. Evidence bound to a revision

Every `evidence` entry in a contract has:

```json
{ "revision": "<sha>", "check": "<command or scenario>", "observed": "<result>", "status": "pass | fail | unresolved", "unverified": "<what this does not cover>" }
```

- The engine compares `revision` with the HEAD of the entity's branch. Evidence from another revision becomes `unresolved` when the contract is loaded.
- A skipped or unavailable check is `unresolved`. A ticket is **certified** only when every acceptance example has `pass` evidence at the merged revision, in the static stage and in the environment.

## 7. Escaped defects

When a defect reaches production, the closing step records: the triggering input, the missing assertion and the narrowest regression case. If the prevention cannot ship with the fix, it gets an owner and a ticket; the learning loop checks whether the same failure returns.

## 8. Learning loop: checks first

`distill` resolves each candidate in this order and states why it did not take the previous one:

1. **Check**: hook, schema rule, lint, test.
2. **Tool**: a CLI or driver that replaces the repeated work (login to an environment, capturing evidence, querying a database, opening a PR).
3. **Text**: a step note, a skill or a rule, with its **scope** (repo, step, task type). Only rules without a scope go to the global `AGENTS.md`.

Reusable tools live in the profile and are reached through the package's ports, so a step calls one command instead of exploring.

## 9. Fixed context with a budget

- `sync --check` fails if the context loaded in every session (composed `AGENTS.md`, memory index, skill descriptions) exceeds a total budget, besides the 24 KB per file.
- Memory entries carry a scope; the memory hook loads the index entries of the current repo and task, not all of them.
- No large shared notes: each step note is self-contained; what every worker needs goes in the brief, which has its own size limit.

## 10. Measurement

- On `step.end`, the journal records the step's calls, average and maximum context, cache read and write, and output, from the transcripts of the worker and its subagents.
- `resolver status` shows cost per step against its budget; `doctor` lists steps that exceeded it.
- Per accepted task: first-pass acceptance (accepted without corrective implementation), rework (human minutes and agent retries after the first submission), escaped defects by severity, and end-to-end cost (agent spend plus human time from the time tracking).
- A **reference ticket** is replayed in the eval: a change that raises its cost more than X % or lowers first-pass acceptance does not go in.

## 11. Documents only with a reader

Agents write prose by default, and every document written is read back later, on every call of the session that opened it. In the two measured tickets the ticket folders held 128 and 328 Markdown files (4.6 MB and 2.1 MB): a PRD and a plan of over 200 KB each, full copies of the PRD per version (55–72 KB each), two versions of an API contract side by side, one file per acceptance criterion duplicated in every version, and dozens of notes restating commits. Versions that coexist make the agent compare them; prose does not fail when the code disagrees with it; nobody reviews 300 documents.

- **State lives in the contract JSON.** A Markdown file exists only when a person reads it to decide; it names that reader.
- **Declared outputs.** `workflow.json` lists, per step, the documents it produces and a size limit for each. A `PreToolUse` hook on `Write`/`Edit` denies a Markdown file in the ticket folder that no step declares, with "this goes in the contract field `<x>`".
- **No versioned copies.** History is the vault's git and the contracts' `history/`. The hook denies names with a version suffix or a history folder.
- **Acceptance criteria are data, then tests.** They live in the task record (section 5) and become evidence (section 6), not one file each.
- **Subagent output goes to the run's scratch in `data/`**, not to the vault, and is removed when the step closes.
- **Generated, not maintained.** `RESUME.md` and any summary are generated from contracts and the journal; nobody edits them.
- **Measured.** `resolver status` shows Markdown count and size per ticket.

## Rollout

1. Coordinator, workers and launcher (1), with the budget in the schema and the budget hook (2).
2. Read guard and agent types (3, 4).
3. Task record and evidence schema (5, 6).
4. Measurement per step and the reference ticket (10).
5. Learning loop and fixed-context budget (8, 9), escaped defects (7).

The first real ticket runs on the new design for two weeks and is compared with the baseline above. Results decide what to expand; the escalation to the user for ambiguous acceptance criteria and failed checks stays manual, and merge permissions are chosen separately from implementation permissions.

## Verified before building

Run on Windows with Claude Code 2.1.314 and Codex 0.166.0, each with throwaway hooks in an isolated config.

| Capability | Claude Code (`claude -p`) | Codex (`codex exec`) |
|---|---|---|
| `PostToolUse` injects `hookSpecificOutput.additionalContext` | yes | yes |
| `PreToolUse` blocks with exit 2 and the reason on stderr | yes | **no**: Codex runs the hook through `pwsh -Command`, which turns exit 2 into 1, and the tool runs |
| `PreToolUse` blocks with `hookSpecificOutput.permissionDecision: "deny"` and `permissionDecisionReason`, exit 0 | yes | yes |
| The model sees the reason and follows the alternative it names | yes | yes |
| Hook payload carries `transcript_path` | yes | yes |
| Transcript lands where `usage` reads it | yes (Orca profile `projects/` folders are links into `~/.claude/projects`) | yes, under `$CODEX_HOME/sessions` |

Consequences:

- **Every block is JSON** (`permissionDecision: "deny"` with the reason, exit 0), never an exit code. `agy-hook` already translates that form for Antigravity. `bash-guard` blocks with exit 2 today, so on Windows it has never blocked in Codex: no Codex rollout contains a hook block, and the real binary let a command it rejects run.
- The budget hook reads `transcript_path` from its payload: no lookup by session.
- A headless worker must get a closed stdin (`codex exec` waits on it otherwise).

Base context of a fresh Claude Code session in the company repo (`/context`, headless), about 43k tokens loaded:

| Part | Tokens | Lever |
|---|--:|---|
| Memory files: repo `CLAUDE.md` 11.1k, composed `AGENTS.md` 5.9k, memory index 4.3k | 21.4k | Half the base. Repo rules with a size budget; memory index filtered by scope (section 9) |
| Built-in tools | 10.3k | Closed `tools` list per agent type (section 4) |
| Skill descriptions | 6k | Budget in `sync --check`; skills scoped to the profile that uses them |
| System prompt | 2.4k | none |
| Custom agent descriptions | 1.9k | Only the profile's agents in its repos |
| MCP instructions | 0.6k | none |

Deferred tools (about 19k) are listed but not loaded. The repo `CLAUDE.md` measured is 26 KB on an old branch; the version being rewritten is 8 KB, about 8k tokens less on every session and every subagent.
