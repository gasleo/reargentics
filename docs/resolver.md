# Resolver

The resolver is the current implementation of the concept in `evolution.md` and changes with each improvement cycle. It runs a ticket through a multi-step workflow one step at a time: it knows which step the ticket is in, loads only what that step needs, saves the step's contract, stops where the user decides, and resumes from the saved contracts in any agent. It follows a plugin + separated interface design: the core owns the engine and the interface; a profile plugs in a concrete workflow and the adapters to its systems.

Each step runs in its own fresh worker: the `resolver` skill is the coordinator, `bin/step` launches the worker with the step's model, effort and budget, and `bin/budget` enforces the budget (`docs/redesign.md`, sections 1 and 2). Where this document says the engine runs a step, read the worker.

## Parts

| Part | What it is | Where |
|---|---|---|
| **Engine** | The `resolver` skill: locate, load, decide the next step, run it, gates and outbound actions, save the contract and stop, `--status` | core, `skills/resolver/` |
| **Interface** | The workflow package format and the port contracts, with JSON schemas | core, this document and `schemas/resolver/` |
| **Workflow package** | One concrete workflow: steps, their notes, routing, contract extensions, ports it needs | a profile (folder named in config) |
| **Port adapters** | Which skill, MCP or command implements each port for that profile | the workflow package's `ports.json` |
| **Example workflow** | A minimal package (intake, plan, implement, review, PR) for anyone using the public repo | core, `examples/resolver-workflow/` |
| **Viewer** | `resolver-view`: web view of a ticket's steps, contracts and journal, live focus | core, `tools/resolver-view/` |
| **Journal** | Flow events in the ticket, diagnostics in data (see `architecture.md`) | `bin/journal` |

The engine never names a step, a company, a tracker or a deploy system: everything specific comes from the package.

## Configuration

```json
"profiles": {
  "acme": {
    "main": "acme",
    "ticketPattern": "ABC-\\d+",
    "resolver": { "workflow": "{{vault.config}}/resolver" }
  }
}
```

The workflow path may point into the vault (so it can be edited in the notes app) or into the profile folder. The engine resolves the profile from the cwd or `--profile`, then reads the package from that path.

## Workflow package

```
<workflow>/
  workflow.json        steps, applicability, routing order, gates, model per step
  steps/NN-<slug>.md   one note per step: Questions · Order · Output contract · Routing · Agents · Tools · Skills
  contract.md          the profile's extensions to the base contract
  orchestration.md     common rules, model per step, checkpoints
  brief.md             common header for every subagent brief
  ports.json           port → adapter
  preflight.json       binaries, env vars and MCP servers the run needs; which ones block
```

`workflow.json` (schema `schemas/resolver/workflow.schema.json`):

```json
{
  "title": "Resolving a requirement",
  "steps": [
    { "id": "00", "slug": "intake", "name": "Intake and triage", "applies": "always", "agent": "researcher", "model": "sonnet" },
    { "id": "06", "slug": "prd", "name": "PRD", "applies": "behavior change", "gates": ["prd"] }
  ],
  "paths": [["00", "06", "08", "10", "12", "15"]],
  "heavy": ["08", "10", "12"]
}
```

## Ticket folder

```
<vault>/<profile>/backlog/<TICKET>/
  RESUME.md                 generated summary to resume by hand
  resolver/
    NN-<slug>.json          one contract per step
    history/NN-<slug>.<n>.json
    journal.jsonl           flow events
```

## Base contract

Every step contract has: `step` (`NN-<slug>`), `ticket`, `answers` (map of question id → `{ value, confidence, origin, resolved?, derived_from? }`, with `origin` one of `deterministic | classified | user | derived` and `resolved: "conservative"` for a routing question under its threshold), `entities[]` (per repo, contract or PR, each with its own `answers`, `actions`, `artifact`), `deviations[]`, `low_confidence[]`, `global_confidence`, `evidence`, `gates`, `actions` (map of name → `pending-ok | pending-user | ok | done | discarded`), `added_steps[]` and `artifact` (step-specific, owned by the package). The package's `contract.md` may add fields, never remove or rename these.

## Ports

| Port | Operations | Typical adapters |
|---|---|---|
| `tickets` | read issue, list subtasks, comment (approval per action) | an issue tracker MCP or CLI |
| `vcs` | branch, push, open PR (approval per action) | `gh`, a PR skill |
| `deploy-gate` | register a change for deploy, read its status | a portal MCP, or manual |
| `environments` | health, logs and events per environment | a cluster MCP |
| `knowledge` | where the product's documentation and catalogs live | a repo path |

`ports.json` maps each port to `{ "kind": "skill|mcp|command|path|manual", "ref": "…", "note": "…" }` (`path` points to a folder, used by `knowledge`; `note` is optional). A step that needs a port the profile does not provide says so and either continues without it or marks itself not applicable; a `manual` port means the user does it and confirms.

## Engine loop

1. **Locate**: profile, workflow package, ticket folder; open or resume the journal run (`journal start --ticket`); run the preflight from `preflight.json`.
2. **Load once per session**: `orchestration.md` (common rules, model per step), `contract.md`, `brief.md`, `workflow.json`. Per step, only that step's note.
3. **Decide the next step**: no folder → the first step; otherwise the first step in the routing order that has no contract, has unanswered gates or `pending-ok` actions of its own, or was reopened by another step's routing. A cut goes to the closing step.
4. **Run the step**: Questions → Order → Output contract → Routing. Heavy reading goes to subagents with `brief.md` first; model and agent from `orchestration.md`; at most three subagents at once.
5. **Gates and outbound actions**: user gates are asked in one batch (at most three questions) and journaled (`gate.wait`, `gate.answer`); outbound actions wait in `actions` as `pending-ok` and are executed only by the engine after an explicit approval for that action.
6. **Save and stop**: write the contract (previous version to `history/`), journal `contract.write` and `step.end`, update `RESUME.md`, show a short summary, and decide whether to cut the session (heavy next step, waiting on someone, large session). Nothing needed to resume may live only in the conversation.

`--status` prints the steps with their state (contracts) and execution (journal) without running anything.

An implement step and its review steps declared in `loops` run through `step loop` (checks, findings, iteration cap, escalation to the user) instead of by hand: see "Loop" in `docs/redesign.md`.
