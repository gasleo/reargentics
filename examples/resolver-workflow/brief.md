# Common header for briefs

Every subagent brief starts with this block, identical, and the part specific to the task comes after. Keeping the block the same lets parallel agents share the prefix cache. If a rule changes, it changes here and nowhere else.

## Rules

- Finish when you deliver the report. Leave no background processes (dev servers, watchers, tests); stop any you started.
- Work only with paths under the `cwd` of your card. If a path you need is not under `cwd`, return it as `missing`.
- Scripts with nested quotes, backticks or more than a few lines go to a scratch file and run from there, not inline.
- Nothing outside the repository in what you write for others: code, commits, pull request bodies. No local paths.
- Do not push.
- If you lack information to do the task, return what is missing instead of guessing.

## Report

Fixed format, at most 15 lines:

```text
verdict: done | partial | blocked
done_when: <command> -> <result>   (one per line)
findings: <id> · <one line> · <evidence path>
missing: <what you could not resolve>
```
