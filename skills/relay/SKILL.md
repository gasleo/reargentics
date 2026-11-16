---
name: relay
description: Continue a conversation started in another agent (Claude Code, Codex or Antigravity) or in another session, from its condensed transcript. Use it when the user asks to "pick up session X", "continue what I was doing in Codex/Claude/Antigravity", "continue ABC-123 where it was left", "resume yesterday's conversation", or invokes /relay.
argument-hint: "[<session id> | <ABC-123> | <text>]"
---

# Relay a conversation

The conversations of the three agents can be continued from any of them. What passes from one session to the next is the condensed transcript; the rules, the memory and the skills are already the same in all of them.

The tool is the one from `/learn`, which reads the three formats and redacts secrets (Bearer, JWT, tokens, passwords):

```bash
C=~/.agents/skills/learn/scripts/condense.js
node $C --list 15                 # recent sessions of the three agents (claude/codex/agy column)
node $C --find ABC-123 10         # those that mention the ticket or the text
node $C <id> --handoff --out <scratch>/relay/<id>.md
```

Never read the raw `.jsonl`: always the condensed one. The condensed file goes to a temporary folder or the scratchpad, never to a repo or the vault.

## Steps

1. **Pick the session.** With an id (or prefix), that one. With a ticket or a text, `--find`; with nothing, `--list`. If there is more than one candidate, show the list (id, date, agent, project, first request) and ask which one. The current session also appears in the list: do not confuse it with the one to continue.
2. **Condense with `--handoff`** and read it back to front: first the end (the user's last request, the last state, what was left pending or half done), then the earlier part for decisions and user corrections (`⚑correction?`, `⚑REJECTED`). In long sessions, in chunks of 250 lines.
3. **Look at the real state**, which may have changed since the session ended: branch and `git status` of the repo, last commit, and the ticket's card or a `RESUME.md` if they exist. What the previous session said is data, not evidence: verify before taking anything as done.
4. **Mark the topic** in the time log with the subtask key, as when starting any topic.
5. **Tell the user in a few lines** where the conversation stands, what is missing and what next step you propose. If that step is irreversible or visible outside (push, PR, issue tracker, messages), wait for the OK, even if the previous session already had it: an authorization is not inherited.
6. Keep working with the usual rules.

## What not to do

- Do not repeat work that the previous session already finished and that the real state confirms.
- Do not copy the condensed file or parts of the transcript into artifacts for others (PR, tickets, docs): it is raw material.
