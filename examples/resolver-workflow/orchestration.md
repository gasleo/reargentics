# Orchestration

How the work of a step is split between the main session and its agents.

## Agents

| Agent | Does | Does not |
|---|---|---|
| **researcher** | Reads the ticket, linked documents and history. Returns a short summary. | Does not read the repository code. |
| **explorer** | Reads code and returns conclusions with `file:line` references. | Edits nothing. |
| **worker** | Edits files and runs tests, builds and hooks. The only one that writes to a repository. | Does not decide the approach, and does not run outbound actions: it leaves them in `actions` as `pending-ok`. |

An agent receives only the context of its task, never the whole session.

## Model by step

| Step | Model |
|---|---|
| 00 intake · 05 close | a mid-size model |
| 01 plan · 03 review | the strongest available, high effort |
| 02 implement · 04 pull request | a mid-size model |

## Rules common to all steps

- **Insufficient confidence.** A classified answer under its threshold goes to the main session; a routing question settles to its conservative value instead.
- **Same error twice.** Stop, state the hypothesis again, and only then continue.
- **Gate loop.** A gate that comes back with changes is applied and asked again; it is not approved by omission.
- **Outbound actions.** Only the main session executes them, after an explicit approval for that action; agents prepare the material (the pull request body, the command) and leave it in the action.
- **Plan review.** The plan is proposed by a worker and reviewed by a subagent with a clean context before the user sees it.
