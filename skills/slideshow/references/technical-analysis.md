# Technical analysis mode

Applies when the source of the deck is an analysis document and not a general topic: a security finding, a post-mortem, an RFC, a migration proposal, a technical-debt survey, a ticket with an investigation inside.

The difference is what is expected from the deck. In a general topic the goal is that a mechanism is understood. Here the goal is that someone can **decide and execute**: what is there, what is wrong, what depends on what, what breaks if you touch it in the wrong order, and what remains unresolved.

From that comes the rule that governs everything else: **the deck does not summarize the document**. A thirty-page analysis does not become a presentation by trimming paragraphs or following its chapters. It becomes one by identifying the entities and relations the document describes, and telling the story those relations form. If the order of your slides is the order of the document's sections, you are almost certainly summarizing.

## Prior step: entities and relations

Before writing a single slide, extract the inventory from the document. It serves as raw material and, above all, reveals the graph the text has scattered.

**Entities:** repositories, services, APIs, databases, pipelines, charts, environment variables, secrets, branches, environments, concrete files, infrastructure components, teams.

**Relations:** which ones matter is what you have to discover — `repo uses secret`, `service consumes API`, `pipeline injects variable`, `chart defines env`, `file hardcodes value`, `test depends on literal`, `component A breaks if B changes`.

Two things jump out when building this inventory, and both are usually the heart of the deck:

- **What is shared.** A secret, a variable or a component that appears in more than one place is, almost always, the real scope of the problem — bigger than the one the ticket title declares.
- **Cycles and preconditions.** When A needs B to be done already and B looks like the natural step to start with, there is the slide that justifies the whole execution order.

## The arc

It is a solid starting point, not a mold. Adapt it to what the document really has: if there is no interesting before/after, that slide does not go; if the execution order is half the finding, it takes three.

1. **What exists.** The system as it is today, drawn, not described. Only the pieces that will take part in the story.
2. **What is wrong.** The finding, with its concrete evidence: the file, the line, the configuration. Without evidence it is an opinion.
3. **What depends on what.** The graph. Here you see why the problem is bigger — or smaller — than it looked.
4. **Blast radius.** What is touched if this changes: repos, environments, teams, deployments. A map, not a list.
5. **Why the obvious path breaks.** The most valuable slide of all, when it exists: the trap that is only seen after reading the code. If the analysis discovered one, it is the climax of the deck.
6. **What changes.** Before and after, side by side, in the same place on the screen.
7. **In what order.** The steps with their preconditions, showing what fails if they are reversed.
8. **What stays open.** Risks the change does not close, decisions that depend on someone else, unanswered questions. A deck that ends in "done" and hides this is useless for deciding.

## Risk

Mark the level when the document allows it, and always say **why** that level: a `CRITICAL` label without a cause is color noise.

Treat as high or critical whatever can affect **production, authentication, the ability to deploy, or more than one repository at once** — those four things are what turn a local change into an incident. The rest is judged by scope and reversibility: what is undone with a revert is not critical even if it is annoying.

Use the template's status tokens and the `.badge` component, which already bring the semantic palette in light and dark: `--status-error` for what is broken or critical, `--status-warning` for what is partial or pending a decision, `--status-process` for what is in progress, `--status-success` for what is already resolved, `--status-neutral` for what does not apply. `--priority-high` is an urgency modifier and overlays the state instead of replacing it, so an item can be in progress and urgent at the same time.

Color never informs alone: always accompany it with the word. On a projector, red and orange are the same color.

## How these slides look

**The dependency graph** is inline SVG with the template's tokens. Resist the temptation to draw everything: a graph with twenty nodes cannot be read projected. Put the entities that take part in the story and group the rest ("the other 6 services"). If the graph has a shared node that is the key to the matter, make it show by position and size, not only by color.

**The execution order** calls for the step-by-step walkthrough pattern of `demos.md`: each step highlights what it touches and says what happens if it is skipped. It is the most direct way to show that the order is a requirement and not a preference.

**The before/after** calls for the A/B toggle, with the container height fixed so the eye can compare. For code changes, two aligned `<pre>` blocks say more than any prose.

## Titles assert

A slide title is the conclusion, not the label of the topic. "Current architecture" says nothing; "The right mechanism is already written, and it is switched off" makes you want to see the slide. If someone reads only the titles in the index, they should take away the whole argument.

## Never copy the secret

These decks are published as an Artifact and shared by link. An analysis of exposed credentials contains the credentials: **do not carry them into the deck.** Not the value, not a prefix, not "the first characters to identify it". Refer to the secret by its location and name — `client_secret` in `PaymentService.cs:47` — which is what is needed to act.

The same goes for tokens, connection strings with a password, internal IPs, customer names and personal data that appear in logs or examples of the document. A deck that reproduces the leak amplifies it.
