# Time tracking by topic or ticket

The machine keeps a log of the time spent on each topic or ticket. Hooks write timestamped events (cwd, git branch, truncated prompt) under `{{data}}/<profile>/time/`, and a topics file holds the topic-change markers. `timereport` crosses both. The tools are in `{{reargentics}}/bin/`: `topic`, `timereport` and `commits`.

**Silent by default.** Never mention the time spent, the tracking or its files unless the user asks. Normal interaction does not change: do not add time summaries at the end of answers and do not announce that something was recorded.

**Mark the topic.** When a new topic starts, record it:

    {{reargentics}}/bin/topic.exe "ABC-123" --note "short description"

- Use the key of the **subtask** in progress (the unit hours are logged against; the active profile says which), never the epic's or the story's. It comes from the git branch, from the flow contract or from what the user says. If the work moves to another subtask of the same ticket, mark again.
- With no ticket, a short descriptive lowercase label (`config agents`, `notes`).
- If you notice late that the change happened earlier, date the marker backwards with `--at <ISO>`: the attribution is recalculated by itself.
- There is no need to mark every message, only topic changes.

**When in doubt, ask.** If it is unclear whether a request continues the current topic or opens a new one, ask briefly and directly before marking. A short question is better than a wrongly attributed entry.

**When asked, answer.** Queries such as "how much time did I spend on X?", "how much in total?" or "export the hours":

    {{reargentics}}/bin/timereport.exe                    # per topic
    {{reargentics}}/bin/timereport.exe --by-day           # day x topic
    {{reargentics}}/bin/timereport.exe --topic ABC-123
    {{reargentics}}/bin/timereport.exe --since 2026-08-01 --until 2026-08-18
    {{reargentics}}/bin/timereport.exe --csv <path.csv>   # for the timesheet

Time is counted by activity: the gaps between events are added up and pauses longer than `idleMinutes` (see the tool's `config.json`) are discarded.

Commits and pushes count too: the git hooks record them in the commit journal under `{{data}}/commits/` and `timereport` adds them (`--no-git` ignores them). To list commits per day or ticket:

    {{reargentics}}/bin/commits.exe --date 2026-10-13 [--ticket ABC-123] [--json]
