# 02 · Implement

Make the approved plan real, in the ticket's branch, with the tests in the same commit as the change they cover. Heavy step: the session is cut before it.

## Questions

| Id | Question | Values | Type | Expected / effect |
|---|---|---|---|---|
| M1 | Do the tests pass? | YES · NO | Verification, deterministic | YES. NO goes back to the worker |
| M2 | Does the change cover each item of the plan? | YES · NO · UNKNOWN | Verification | YES. NO lists what is missing |

## Order

M1 first: it is a command. M2 only when M1 passes. The worker commits locally; pushing is an outbound action and stays `pending-ok` in `actions`.

## Output contract

```json
{
  "step": "02-implement",
  "ticket": "ABC-123",
  "answers": {
    "M1": { "value": "YES", "origin": "deterministic" },
    "M2": { "value": "YES", "confidence": 0.87 }
  },
  "global_confidence": 0.87,
  "actions": { "push service-a": "pending-ok" },
  "artifact": {
    "commits": [{ "hash": "abc1234", "subject": "fix(ABC-123): validate empty input" }],
    "tests": [{ "command": "npm test", "result": "42 passed" }]
  }
}
```

## Routing

| Result | Goes to |
|---|---|
| M1 and M2 as expected | 03 review |
| M1 = NO twice with the same error | Same-error checkpoint, then back to 01 if the hypothesis changes |

## Agents

| Question | Who gathers the state | Source | Who answers |
|---|---|---|---|
| M1 | worker | The test command | deterministic |
| M2 | explorer | The diff against the plan | the main session |
