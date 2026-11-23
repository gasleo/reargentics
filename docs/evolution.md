# How the workflow evolves

The resolver and everything around it (launcher, steps, schemas, hooks, profiles) is not a finished design: it is the current answer to a set of objectives, and it is replaced as soon as the evidence shows a better one. `redesign.md` and the loop are iterations of this cycle, not its end. What must survive every iteration is the objective and the concept below; any implementation that keeps them may replace the current one, from a single flag to the whole engine.

## The concept (invariant)

- **Understand before touching.** A bug is reproduced and its cause confirmed before a fix; a feature has its behavior, acceptance and failure examples before code.
- **A contract between steps.** Each unit of work leaves its state as data that the next one reads; nothing needed to continue lives only in a conversation.
- **The user decides** scope, disputes and every action visible outside; the agent asks only what is the user's decision.
- **Implement, validate, change, until objective evidence says done.** Deterministic checks first, a reviewer finds what checks cannot, a bounded number of rounds, and escalation when there is no progress.
- **Evidence bound to what it proves**: the revision, the command, the observed result; a skipped check is unresolved, not passed.
- **Small, fresh context per unit of work**, with limits enforced by mechanisms, not by sentences.
- **Measure accepted outcomes**: cost, rework and escaped defects per accepted task, against a baseline.

Step numbers, the launcher, runners, schemas, the coordinator skill and the per-profile notes are means. They change freely when a change serves these better and the measurement says so.

## The cycle

Run it weekly, or earlier when enough learning has accumulated (many pending candidates, a ticket that went badly, a new capability in an agent or model).

1. **Learn.** `/learn` over the sessions since the last cycle extracts candidates with evidence: corrections, failures, retries, repeated sequences.
2. **Measure.** Turn the candidates and the run data into numbers: journals, contracts, step usage (calls, context, cost), failures by cause, rounds and hand-written context. A perceived problem is checked against the data before it drives a change; in the first cycle "blocked by context" turned out to be a launcher environment bug and a closing protocol, not context size.
3. **Analyze with several independent views.** The same brief and evidence go to agents of different providers (Claude, Codex, Antigravity, via Orca workers or subagents), each writing its own proposal without seeing the others, plus research: NotebookLM (the topic notebook and a deep research whose sources are imported with approval) and the web. Agreement between independent views is signal; a claim that only one source makes is checked before it is used. Every claim about a tool or flag is verified by running it.
4. **Synthesize.** One recommended design, the alternatives dropped and why, and a migration in stages, each stage small enough to measure on its own. The user approves before implementing.
5. **Implement and verify.** Each stage in its own worktree and branch, with tests in the same commit, then run end to end in an isolated environment the way a ticket would (not only the suite), and merge only after that.
6. **Compare.** The next real tickets are compared with the baseline of the previous cycle. What did not improve the measure is reverted or redesigned; what did becomes the new baseline.

Small corrections (a rule, a check, a note) keep landing through `distill` between cycles. A candidate that questions the design itself waits for the next cycle.

## Record

Each cycle leaves, in the active profile's vault: the evidence and numbers used, the proposals of each view, the synthesis with its decision, and the result against the baseline. The repo keeps only what changed (code, schemas, docs) and why, in its commits.
