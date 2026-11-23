# 03 · Review

Review what was written before it leaves the machine. Applies to every ticket that changed code.

## Questions

| Id | Question | Values | Type | Expected / effect |
|---|---|---|---|---|
| V1 | Is everything that was added covered by a test? | YES · NO · UNKNOWN | Verification | YES. NO lists what is uncovered |
| V2 | Does the diff contain anything outside the scope of the plan? | YES · NO · UNKNOWN | Verification | NO |
| V3 | Is there a security-relevant change (auth, input handling, secrets)? | YES · NO · UNKNOWN | Routing, conservative YES | YES adds a security finding pass |

## Loop

03 is the review of the `build` loop and **never modifies code**: it reads `git diff <base>` and returns `findings`: `{ "severity": "blocker|major|minor", "where": "file:line", "issue": "..." }` for each new problem (no `id`), and for each finding the prompt lists as addressed a verdict with its `id`: `"status": "closed"` or `"open"`. Only blockers keep the loop going; it may also add `checks` (a command that proves a finding) and `guardrails`.

## Order

The reviewer has a clean context: it receives the diff, the plan and the tests, never the implementer's reasoning. Findings are listed with `file:line`; only what the change introduced blocks, what was already there is reported apart.

## Output contract

```json
{
  "step": "03-review",
  "ticket": "ABC-123",
  "answers": {
    "V1": { "value": "YES", "confidence": 0.9 },
    "V2": { "value": "NO", "confidence": 0.88 },
    "V3": { "value": "NO", "confidence": 0.8 }
  },
  "global_confidence": 0.63,
  "artifact": {
    "findings": [{ "id": "F1", "severity": "suggestion", "status": "open", "where": "src/save.js:42" }]
  }
}
```

## Routing

| Result | Goes to |
|---|---|
| No open blocking finding | 04 pull request |
| A blocking finding | Back to 02 with the finding |

## Agents

| Question | Who gathers the state | Source | Who answers |
|---|---|---|---|
| V1 to V3 | explorer (clean context) | The diff, the plan and the tests | the main session |
