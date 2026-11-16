# 05 · Close

Leave the ticket in a state anyone can read. Applies to every run, including one cut short.

## Questions

| Id | Question | Values | Type | Expected / effect |
|---|---|---|---|---|
| C1 | Is any action still `pending-ok`? | YES · NO | Verification, deterministic | NO: each one is `done` or `discarded` by the user |
| C2 | Does what was merged match what was approved in the plan? | YES · NO · UNKNOWN | Verification | YES. NO lists the drift |

## Order

C1 is a read of the saved contracts. C2 compares the plan with the pull request. A run that was cut (rejected plan, not enough detail) closes here in an abbreviated form: summary and the reason.

## Output contract

```json
{
  "step": "05-close",
  "ticket": "ABC-123",
  "answers": {
    "C1": { "value": "NO", "origin": "deterministic" },
    "C2": { "value": "YES", "confidence": 0.85 }
  },
  "global_confidence": 0.85,
  "artifact": {
    "summary": "Empty input is rejected before saving; covered by a unit test.",
    "follow_ups": []
  }
}
```

## Routing

| Result | Goes to |
|---|---|
| C1 = NO and C2 = YES | The run ends |
| C1 = YES | Back to the step that owns the action |

## Agents

| Question | Who gathers the state | Source | Who answers |
|---|---|---|---|
| C1 | researcher | The saved contracts | deterministic |
| C2 | researcher | The plan and the pull request | the main session |
