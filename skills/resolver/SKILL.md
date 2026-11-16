---
name: resolver
description: "Runs a ticket through the active profile's multi-step workflow one step at a time: opens or resumes the ticket folder, runs the next step with its questions, contract and routing, stops at the user's gates and resumes from the saved contracts in any agent. Use only when the user invokes /resolver."
disable-model-invocation: true
argument-hint: "<TICKET> [--status] [--step NN] [--profile <id>]"
---

# /resolver — Resolve a ticket with the workflow

The engine of the resolver (design in `docs/resolver.md` of the reargentics repo). It does **not** reimplement the steps: it reads each step's note and follows it. Its job is to know which step the ticket is in, load only what that step needs, save the contract and stop where the user decides. The engine never names a step, a tracker or a deploy system: everything specific comes from the workflow package of the profile.

## Arguments

| Form | What it does |
|---|---|
| `/resolver ABC-123` | If the ticket has no folder, starts at the first step. If it has, **resumes**: runs the next step. |
| `/resolver ABC-123 --status` | Shows which step the ticket is in and what is missing, without running anything. |
| `/resolver ABC-123 --step NN` | Runs one step again (for example after a dependency changed). |
| `--profile <id>` | Uses that profile instead of the one the cwd belongs to. |

Without a ticket, ask which one. Normalize the key to upper case.

## Step 0 — Locations

1. **Profile**: `--profile`, else the profile whose `repos` globs contain the cwd (the first active profile whose `ticketPattern` matches the key if the cwd matches none). Read it from `~/.reargentics/config.json`.
2. **Workflow package** (`<workflow>`): `profiles.<id>.resolver.workflow` in that file (the Vault section of the composed `~/.agents/AGENTS.md` shows the resolved vault paths). If the profile has none, stop and say so: the user sets it, and `{{reargentics}}/examples/resolver-workflow/` is a minimal package to start from.
3. **Ticket folder** (`<ticket>`): `<vault>/<main>/backlog/<TICKET>/` of the profile; create it if missing. Contracts live in `<ticket>/resolver/`, one file per step, `NN-<slug>.json`. A step that runs again moves its previous version to `<ticket>/resolver/history/NN-<slug>.<n>.json`; a contract is never overwritten without saving it.
4. **Time tracking**: mark the topic with the key hours are logged against (the profile's rules say which: `{{reargentics}}/bin/topic.exe "<KEY>" --note "<summary>"`) and mark again when the work moves to another key. Silently: do not mention it.
5. **Journal**: open or resume the run with `{{reargentics}}/bin/journal.exe start --ticket <TICKET> --profile <id>`. From there the hooks record agents and tool errors by themselves; you record steps, gates and actions with `journal.exe emit` (below). Not with `--status`.
6. **Preflight**: with the journal open, run `node {{reargentics}}/tools/resolver-view/src/cli.js preflight <TICKET>` (also when resuming). It checks `<workflow>/preflight.json`. If it exits non-zero, `journal.exe emit block --data '{"causa":"ambiente","detalle":"preflight: <what is missing>"}'` and stop until it passes; warnings do not stop. If `orchestration.md` of the package states an exception to the preflight, apply it as written.

## Journal

`journal.exe emit <type> [--step NN] [--data JSON]`. The step is inherited from the last `step.start`; `step.end` still needs `--step`, always pass it. `--data` is a JSON object with what is specific to the event. If an `emit` fails, say so and go on: the journal does not stop the flow. Each new session, in any agent, runs `journal.exe start` (or resumes) before the first `emit`.

| When | Event |
|---|---|
| A step starts | `step.start --step NN --data '{"motivo":"inicial\|ruteo\|--paso\|corte"}'` |
| Routing reopens a finished step | `step.reopen --step NN --data '{"por":"MM"}'` |
| The user is asked something | `gate.wait --data '{"tipo":"<gate from workflow.json>\|otro","pregunta":"…"}'` |
| The user answers | `gate.answer --data '{"tipo":"…","respuesta":"…"}'` |
| An outbound action is left pending | `action.pending --data '{"nombre":"…","tipo":"push\|pr\|ticket-comment\|publish\|environment-script\|ticket"}'` |
| That action is approved, executed or discarded | `action.ok` · `action.done` · `action.discard` with `{"nombre":"…"}` |
| Orchestrator checkpoint | `checkpoint --data '{"momento":"antes-del-plan\|mismo-error\|antes-de-listo","veredicto":"sigue\|replantear\|falta"}'` |
| Block and unblock | `block --data '{"causa":"mcp\|credencial\|ambiente\|contradiccion-notas\|otro","detalle":"…"}'` · `unblock` |
| Material for `learn` | `note --data '{"texto":"…"}'` |
| A contract is written | `contract.write --file <ticket>/resolver/NN-<slug>.json` (computes the sha256) |
| A step ends | `step.end --step NN --data '{"resultado":"hecho\|esperando-usuario\|bloqueado\|corte"}'` |
| The session is cut at the end of a step | `note --data '{"tipo":"session.cut","motivo":"paso-pesado\|espera\|contexto","sigue":"NN"}'` |
| The last step closes the ticket | `journal.exe end` |

## Step 1 — Load only what is needed

Once per session, from `<workflow>`:

- `orchestration.md`: common rules, model per step and the routing item of the classified-output pattern.
- `contract.md`: the package's extensions to the base contract.
- `brief.md`: goes identical at the start of every subagent brief.
- `workflow.json`: steps, applicability, gates, heavy steps and typical paths. `ports.json`: which adapter serves each port.
- When resuming a multi-session step, compare the contract with the `git log` of each repository before planning: another session or agent may have committed without updating it.

Per step, **only that step's note** (`<workflow>/steps/NN-<slug>.md`). Do not load the others: the previous step's contract is what travels.

## Step 2 — Decide the next step

- **No contracts** → the first step of `workflow.json`.
- **With contracts** → the list of steps is the one the first step's contract lists in its `artifact` (when the package defines it) plus every `added_steps` of the saved contracts. The next step is the first of that list, in the routing order of `workflow.json`, that:
  - has no contract, or
  - has a contract with **its own gates unanswered** or **`pending-ok` actions** that the step itself must execute, or
  - was reopened by another step's routing.
- **They do not reopen a step**: journal alerts (shown as "with alerts" in `--status`), nor a `pending-user` action that depends on a third party or a later step. They are listed in the summary, but routing goes on.
- **Actions already done in another step** (a push of one step executed in a later one) are not pending. If you find them open, close them in the contract where they were born (Step 5) before deciding.
- **Cut**: if a contract marks a cut (rejected, not reproducible, escalated), the next one is the closing step, in its short form.
- With `--step NN`, that one.

Show in one line: ticket, the step that will run and why, and record `step.start` (or `step.reopen` if routing reopened it).

## Step 3 — Run the step

Follow the note in this order: **Questions → Order → Output contract → Routing**.

- **Who gathers the state**: the **Agents** table of the note. What reads a lot of code or logs goes to a subagent that returns a short summary; the state is not dumped into the conversation.
- **Deterministic** questions: run the command or the check the note says and record `"origin": "deterministic"`.
- **Classified** questions: answer with the confidence that fits and apply the question's threshold; binary routing questions under their threshold go to the conservative value (`"resolved": "conservative"`).
- **Briefs**: `brief.md` first and the task after, at most 3 subagents at a time.
- **Model and agent**: launch each subagent with the model and agent of the model-by-step table in `orchestration.md` (in Claude Code the `model` parameter; in Codex `model` and `model_reasoning_effort`). If the table asks for another agent, it goes as an Orca worker (skill `orchestration`) with the previous contract in the brief. Fable is never used.
- **Independent plan review**: where a step has a plan, a worker proposes it and **a subagent with a clean context** reviews it, never the main model. Only then does it go to the user's gate.
- **Skills that already exist**: when a step note names a skill, invoke it from the step; do not reimplement it.
- **Ports**: when a step needs tickets, version control, a deploy gate, environments or documentation, use the adapter in `ports.json`. A port the profile does not provide: say so and either continue without it or mark the step not applicable; a `manual` port means the user does it and confirms.

## Step 4 — Gates and outbound actions

- **User gates** (the ones in `workflow.json`): ask and save the answer with `"origin": "user"`. Collect in **one batch** what can be, at most three questions. Each gate goes to the journal with `gate.wait` when asked and `gate.answer` when answered. This also holds outside a formal step: every user answer that changes a contract is recorded **in the same call** that writes the contract, not after.
- **Outbound actions** (push, pull request, a comment on the tracker, publishing, running a script in an environment, creating a ticket): they stay in `actions` as `pending-ok`. They run only with an explicit approval for **that** action, and **this skill (the orchestrator) runs them, never a subagent**: the subagent prepares the material (the PR body, the comment text, the command) and leaves it in the action. An earlier approval does not extend. In the journal: `action.pending`, then `action.ok` and `action.done`, or `action.discard`. Writes to a tracker show the exact text and the ticket first.
- **Threshold gates**: before saying they passed, show a result-against-threshold table. A user's approval covers only what was asked, not a changed acceptance criterion or an action someone added.
- **Nothing outside the repository** in what goes out: PRs, docs and comments carry the content, not local paths.

## Step 5 — Save the contract and stop

1. Build the contract with the base schema (`docs/resolver.md`, "Base contract") plus the package's `contract.md`: common fields at the root, the step's own in `artifact`, `entities` in steps by repository, contract or PR.
2. **Verify it by hand** before writing (or with `node {{reargentics}}/scripts/validate-workflow.mjs <workflow> <contract.json>`): correct `origin`, global confidence without the deterministic, user, derived and binary-routing answers, valid `actions` states, `added_steps` with what routing activated.
3. Write it to `<ticket>/resolver/NN-<slug>.json` (if it existed, the previous version goes to `history/`) and record `contract.write --file` with that path.
   - **Actions born in another step**: if this step executed or discarded an action that appears in an earlier contract, update that contract too, with its previous version in `history/`. An action is closed where it was born.
4. If the viewer is running, mark the focus: `node {{reargentics}}/tools/resolver-view/src/cli.js focus NN`. If it is not running, do not start it.
5. Show the user a **short summary**: answers outside what was expected, pending gates and actions, and the next step according to routing.
6. Record `step.end` with the result. If it was the last step, close the run with `journal.exe end`.
7. **Stop and decide whether to cut the session.** One step at a time: the next one runs when the user asks. Before stopping, decide whether to go on in this session or in a new one:

   | When the step closes | What to do |
   |---|---|
   | The next step is heavy (`heavy` in `workflow.json`) | Cut |
   | The step is left waiting for the user or a third party (approval, deploy) | Cut: the wait usually outlasts the cache lifetime and resuming here rereads everything uncached |
   | The session is already large (many turns, a compaction, several days) | Cut |
   | The next step is light and the user is present | Go on with "go on" |

   **Before cutting**, check that nothing lives only in the conversation: each user decision, finding and pending action must be in a contract or in the journal. If resuming would need a paragraph of context, something is missing from the ticket folder: complete it there. Record the cut (`note` with `"tipo":"session.cut"`) and end the summary with the prompt to resume, which is always the same:

   ```
   /resolver <TICKET>
   ```

## `--status`

Without running anything, execute `node {{reargentics}}/tools/resolver-view/src/cli.js status <TICKET>` and show its output: steps with their state (from the contracts) and their execution (from the journal: attempts, time, agents, errors), time waiting for the user, tokens per model, open gates, repeated errors and pending actions. It does not need the viewer server. End with the next step. If the command fails, build the table by hand from the contracts.

## Rules

- **Confirmation before anything that goes outside**, always, even if the step note does not repeat it.
- **Do not commit for the user** and do not push without their approval.
- **If a note contradicts another, or something is missing to decide**, do not settle it yourself: say so and ask. Record it as material for `learn` in the closing step's contract.
- **If an artifact invalidates assumptions of closed steps** (for example an endpoint contract that disproves an earlier "does not exist"), reopen those steps with `--step`, with the previous contract in `history/`, before redoing what depends on them.
- **If a step note is not enough to run it** (a missing credential, an MCP that does not connect), record it in the contract and in the journal (`block`) and stop with the explicit block.
- **Same error twice**: if the journal shows two `tool.error` with the same `fingerprint` in the step, it is the "same error" checkpoint of `orchestration.md`: record it with `checkpoint` and restate the hypothesis before going on.
- **Picking up what another agent did**: read the contracts in `<ticket>/resolver/` and the journal before deciding; do not run a closed step again.
