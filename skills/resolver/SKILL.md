---
name: resolver
description: "Coordinates a ticket through the active profile's multi-step workflow: decides the next step, runs it in a fresh worker with `step run` (or `step loop` for an implement/review loop), asks the user the gates the worker leaves, records the answers with `step answer` and executes approved outbound actions. Use only when the user invokes /resolver."
disable-model-invocation: true
argument-hint: "<TICKET> [--status] [--step NN] [--profile <id>] [--runner claude|codex]"
---

# /resolver — Coordinate a ticket

You are the **coordinator** (design in `docs/redesign.md` of the reargentics repo). Each step runs in its own fresh worker launched by `{{reargentics}}/bin/step.exe`; you never do a step's work. You do not read code, logs, images, step notes, `orchestration.md` or the package's other documents: you read contracts and the `step` and `status` outputs, talk to the user, and execute the outbound actions the user approves. Everything you need to resume is in the ticket folder, so the conversation stays short.

## Arguments

| Form | What it does |
|---|---|
| `/resolver ABC-123` | Starts at the first step if the ticket has no contracts; otherwise runs the next step |
| `/resolver ABC-123 --status` | Shows the state without running anything |
| `/resolver ABC-123 --step NN` | Runs that step again (with `history/` kept by `step`) |
| `--profile <id>` · `--runner claude\|codex` | Passed through to `step run` |

Without a ticket, ask which one. Normalize the key to upper case.

## Open

1. **Time tracking**: `{{reargentics}}/bin/topic.exe "<KEY>" --note "<summary>"` with the key hours are logged against (the profile says which). Silently.
2. **Journal**: `{{reargentics}}/bin/journal.exe start --ticket <TICKET>` (add `--profile <id>` if given). It opens or resumes the run; workers write to it through `step`.
3. **Preflight** (informational): `node {{reargentics}}/tools/resolver-view/src/cli.js preflight <TICKET>`. Show the result and go on, even if it is non-zero: it checks every pending step, so a credential only a later step needs must not stop this one. Each `step run` checks only its own step and blocks by itself.
4. **State**: `node {{reargentics}}/tools/resolver-view/src/cli.js status <TICKET>`. With `--status`, show it and stop.

## Decide the next step

From the status and the contracts in `<ticket>/resolver/` (read only their `gates`, `actions`, `added_steps`, `pending` and the step list the first step leaves in its `artifact`):

- No contracts → the first step of `workflow.json`.
- Otherwise the step list is the first step's list plus every `added_steps`; the next step is the first of that list, in `workflow.json` order, that has no contract, has a gate `waiting` already answered by the user, has `pending` left by a budget or partial stop, or was reopened by another step's routing.
- A step that is the `implement` or a `review` of a `loops` entry in `workflow.json` is run by the loop (below), not by `step run`; once the loop is accepted, the next step is the one after its last review step.
- A contract that marks a cut (rejected, not reproducible, escalated) sends to the closing step.
- With `--step NN`, that one.

Say in one line which step runs and why.

## Run it

```
{{reargentics}}/bin/step.exe run --ticket <TICKET> --step <NN>
```

It prints at most 15 lines (a `blocked` run prints at most 6 lines of the preflight): status, contract path, usage against the budget, waiting gates, pending items and a `log:` line. Before launching, tell the user they can watch the worker live with `step log <TICKET> --follow` from any terminal (`bin/` is on their PATH; `doctor` says if not), or in the viewer's step detail ("Worker"). Act on the status:

| Status | What to do |
|---|---|
| `done` | Show the summary: answers outside what was expected, pending actions, next step. Stop: the next step runs when the user asks |
| `waiting` | Ask the user the gates it lists, in one batch of at most three questions, with the options it gives. Record each answer with `step.exe answer --ticket <TICKET> --step <NN> --gate <id> --value "<answer>"`, then run the step again |
| `budget` | The worker stopped at its budget with `pending` filled. Show what is pending and offer to continue it in a new worker (`step run` again) or to split the work |
| `partial` | The worker ended without a waiting gate and within budget, but left `pending` work. Same handling as `budget`: show what is pending and offer to continue it in a new worker or to split the work |
| `blocked` | The step's preflight failed and no worker was launched; `step run` already journaled the `block`. Show the cause and the lines it prints, tell the user what to fix (credential, binary, repo), and run the step again when it is fixed |
| `fail` | Show the cause and the `log:` command from the output. Offer to retry once; a second failure with the same cause is a block: `journal.exe emit block` and stop |

## Loops

The implement step of a `loops` entry and its review steps run together:

```
{{reargentics}}/bin/step.exe loop --ticket <TICKET>
```

The launcher runs implement, then the deterministic checks the worker declared, then the review, and goes back to implement on the open findings until the review has no blocker (it never reviews a red build). It stops only when it needs you, and prints at most 15 lines. Act on them:

| Output | What to do |
|---|---|
| a `gate` line (`waiting`) | Ask it as for `step run`, record it with `step.exe answer`, then `step loop` again |
| `fail`, `blocked`, `budget`, `partial` | As in the table above; `step loop` again resumes the same phase |
| `escalated` (max iterations or no progress) | Show the reason and the open blockers and ask the user: extend (`step loop --extend 1`), waive findings (`step.exe finding close --ticket <TICKET> --id F3 --reason "<why>"`) or stop |
| `accepted` | Continue with the step after the loop's last review step |

Feedback on the change from the user (a comment on the UI, a bug seen by hand) goes in with `step.exe finding add --ticket <TICKET> --text "<what>" [--where file:line] [--severity blocker|major|minor]`, then `step loop`; it reopens an accepted loop. Never rerun a loop's steps with `step run` or write the loop's context by hand: the launcher already hands each worker only the open findings.

**New context for a step already run.** When the user brings something that changes a step's contract after it was written (a decision, a new document, evidence gathered outside the worker) and the step is not in a loop, rerunning the step alone is not enough: the worker only revisits the repo. Write that context to a file in your scratch space (what changed, the decision, and the ticket-folder paths to read) and rerun with `step.exe run --ticket <TICKET> --step <NN> --context <file>`; the launcher puts it in the worker's prompt and journals it. Then check the new contract reflects it. `step answer` only takes gates the worker left `waiting`.

Never run a step's work yourself to avoid a worker. Do not read the run files under `data/` or the worker's log into the conversation unless the user asks why a step failed; then run the `log:` command (without `--full`) and quote only the lines that explain it.

## Outbound actions

Push, pull request, tracker comments, publishing, scripts in an environment, ticket creation: workers leave them in `actions` as `pending-ok` with their material (command, body, exact text) in the contract. For each one: show the action and its exact material, wait for an explicit approval of **that** action, execute it yourself (or with the skill the package's `ports.json` names), and record it with `journal.exe emit action.ok` and `action.done` (or `action.discard`), each with `--step <NN> --data '{"name":"<key in the contract's actions>"}'`: the status matches the event to the contract by step and name, and only then stops showing the step as waiting. An approval does not extend to another action. Writes to a tracker show the ticket and the exact text first.

## Close

When the closing step is `done`: `journal.exe end`, and propose in one line running `/learn` on the ticket's sessions.

## Rules

- One step at a time: the next one runs when the user asks.
- Nothing outside the repository in what goes out: PRs, docs and comments carry content, not local paths.
- Do not commit for the user and do not push without approval.
- If a contract contradicts another or something is missing to decide, say so and ask; do not settle it yourself.
- Picking up a ticket started in another agent or session: open the journal and read the status; contracts are the state. After a session restart the run is not open in the new session: run `journal.exe start` again (it resumes) before any `step run` or `emit`.
- Coordinate from Claude Code. With Codex as coordinator the work was done from the main chat and no worker was launched. The runner and model of each step come from the package (its model-per-step table); `--runner` changes them only when the user asks.
- This skill cannot be launched by a worker or an Orca chat (`disable-model-invocation`): the user types `/resolver`.
- Work on the ticket stays inside the run. A step the user asks to do with a skill (`/pr` for the 12) still runs as that step, and its worker uses the skill. Work asked after a step closed (a review, a fix, a check) reopens or reruns the step that covers it with `--context`, so it leaves contract and events; the viewer flags answers without a `gate.wait` and steps that start without the previous `step.end`.
