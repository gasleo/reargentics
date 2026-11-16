# 04 · Pull request

Open the pull request with before and after evidence and what was tested. Applies when there is code to change.

## Questions

| Id | Question | Values | Type | Expected / effect |
|---|---|---|---|---|
| X1 | Does the body say what changed, why and how it was tested? | YES · NO | Verification, deterministic (checklist) | YES. NO completes it |
| X2 | Is there before and after evidence attached, not cited as a local path? | YES · NO · NOT-APPLICABLE | Verification | YES, or NOT-APPLICABLE for a change with no visible behavior |

## Order

The worker drafts the title and body and leaves the push and the opening as actions. The main session executes each one only after an explicit approval for that action.

## Output contract

```json
{
  "step": "04-pull-request",
  "ticket": "ABC-123",
  "answers": {
    "X1": { "value": "YES", "origin": "deterministic" },
    "X2": { "value": "NOT-APPLICABLE", "confidence": 0.9 }
  },
  "global_confidence": 0.9,
  "actions": { "push service-a": "pending-ok", "open pr service-a": "pending-ok" },
  "artifact": {
    "pr": { "title": "fix(ABC-123): validate empty input", "body": "…", "url": null }
  }
}
```

## Routing

| Result | Goes to |
|---|---|
| Actions done or discarded | 05 close |
| X1 = NO | Back to the worker |

## Agents

| Question | Who gathers the state | Source | Who answers |
|---|---|---|---|
| X1 | worker | The body against the checklist | deterministic |
| X2 | explorer | The evidence against the visible behavior | the main session |
