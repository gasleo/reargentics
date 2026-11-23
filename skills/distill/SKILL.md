---
name: distill
description: Consolidates the learning candidates that `learn` left in `{{data}}/learning/candidates.jsonl` — deduplicates, resolves contradictions, picks where each one lands (memory, AGENTS.md, a workflow step note, a skill, the backlog) and, with one approval per batch, writes them to their destination. Use it when the user invokes `/distill`, asks to "consolidate what was learned", "apply the candidates", "what do we do with what came out of learn", or when the SessionStart hook reports 10 or more pending candidates and the user accepts.
---

# Distill

Steps 3 and 4 of the learning loop: capture (hook) → reflect (`learn`) → **consolidate → approve** (this skill).

**Underlying rule:** an improvement does not exist until it is where it is used. A candidate is resolved when its text landed in the destination file, not when it landed in an analysis note.

## Files

| File | What it is |
|---|---|
| `{{data}}/learning/candidates.jsonl` | Candidates from `learn`. This skill changes their `status` and adds `resolution` and `resolved` |
| `{{data}}/learning/queue.jsonl` | Sessions captured by the SessionEnd hook. `learn` reads it, not this skill |
| `{{data}}/learning/processed.jsonl` | Sessions already processed by `learn` |

Candidate statuses: `pending` · `applied` · `backlog` (a tool or skill to build, not text) · `superseded` (by another candidate) · `discarded`. These are the literal values stored in the file; `learning migrate` converts files written with the old Spanish schema.

## Flow

### 1. Load

List the `pending` ones, one line each (short id, type, proposed destination, confidence, candidate trimmed to ~200 characters). If there are fewer than 3, say so and ask whether it is worth running now.

### 2. Consolidate

- **Duplicates:** candidates that say the same thing with different evidence are merged into one change; the evidence is joined.
- **Contradictions:** if two candidates contradict each other, the most recent one with direct evidence wins and the old one becomes `superseded`. State it explicitly in the preview.
- **Already covered:** check against `MEMORY.md` and the memory files, `~/.agents/AGENTS.md`, the repo's `AGENTS.md`/`CLAUDE.md` and the skills. If covered, `discarded` with the path that covers it.
- **Final destination**, one per change, with the exact path ("lands in"):

| Kind of content | Destination |
|---|---|
| Fact about how to work in a project, user preference | project memory (file + line in `MEMORY.md`) |
| Rule that holds in every project | `~/.agents/AGENTS.md`, "Learned working rules" section (then `sync-agents.mjs --home` for the other agents) |
| How a ticket is resolved | the step note of the active profile's resolver workflow |
| How the flow is orchestrated | the active profile's resolver skill |
| Correction to a skill's output | that skill, unless a third party installs it (an installer that updates it on its own): then it goes to `~/.agents/AGENTS.md`, because editing it blocks its update |
| Procedure repeated 3 or more times | new skill, or backlog if it is not built now |
| Tool (script, CLI, change to the journal or the flow) | the backlog of the active profile's resolver architecture note |
| System knowledge of a product | not for this skill: that product's knowledge base |

Group into **changes** (one change = one destination file or one coherent block of a file), ordered by dependency: what other changes cite goes first.

### 3. Preview and approval

Show:

1. Duplicates, contradictions and discards, in short bullets.
2. The table of changes: `#`, destination, what changes, source candidates.
3. The first change with the exact text to be written.

Ask **once per batch**: apply everything, choose by number, or view/edit one. If the destination is a step-by-step workflow with its own rule of one part at a time with approval, then unless the user said "all", advance one change at a time.

Nothing is written without that approval. An approval for one batch does not extend to the next.

### 4. Apply

- **Before writing:** if the destination is in the vault (a local git repo), work on a clean tree and leave the change in its own commit (`docs(learning): …`) at the end, so it shows in `git diff`. Outside a repo, copy the file to `<file>.bak-distill` before touching it.
- **Edit in the style of the destination file:** same language, density and format; Markdown without hard wraps. Targeted, unique replacements; edit scripts go to a scratchpad file, not `node -e`.
- **Verify:** that each replacement anchor is unique; re-read only what changed.
- **Changes in product repos:** left uncommitted; say so and commit only with an OK.

### 5. Record and close

- In `candidates.jsonl`, per candidate: `status`, `resolution` ("applied: <file>", "backlog: <note>", "superseded by <id>", "discarded: <path that covers it>") and `resolved` (date).
- Show a final table: change, file, what remained; and the counts per state.
- Say what remained uncommitted and where.

## Rules

- **Never approve on the user's behalf.** The hook notifies; the decision is always the user's.
- **No secrets** in memory, AGENTS.md or notes: if evidence carries something that looks like a credential, `[REDACTED]`.
- **Neutral language:** the user is "the user"; third parties are named without inferring gender.
- **Design changes wait for the cycle:** a candidate that questions the design of the workflow (not a rule, a check, a tool or a note) goes to the backlog for the next improvement cycle (`docs/evolution.md` in the reargentics repo), where it is measured and analyzed by several providers before anything changes.
- **Do not invent rules:** every change must come from a candidate with evidence. If a new idea shows up while consolidating, it is proposed as a separate candidate, not slipped into a change.
