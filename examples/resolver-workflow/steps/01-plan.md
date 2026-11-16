# 01 · Plan

Decide what to change before changing it. Applies when the intake says there is code to change.

## Questions

| Id | Question | Values | Type | Expected / effect |
|---|---|---|---|---|
| P1 | Does the plan attack the cause and not the symptom? | YES · NO · UNKNOWN | Verification | YES. NO sends it back to the worker |
| P2 | Is the scope the one of the ticket? | YES · NO · UNKNOWN | Verification | YES. NO lists what is extra |
| P3 | Does something equivalent already exist in the code? | YES · NO · UNKNOWN | Verification | NO. YES makes the plan reuse it |

## Order

The worker proposes the plan from the intake contract. A subagent with a clean context reviews it and answers P1 to P3 over the plan and the code it names. Only then does the user see it, at the `plan` gate; adjustments are applied and the gate is asked again.

## Output contract

```json
{
  "step": "01-plan",
  "ticket": "ABC-123",
  "answers": {
    "P1": { "value": "YES", "confidence": 0.86 },
    "P2": { "value": "YES", "confidence": 0.9 },
    "P3": { "value": "NO", "confidence": 0.82 }
  },
  "global_confidence": 0.64,
  "artifact": {
    "plan": [{ "repo": "service-a", "change": "validate the input before saving", "tests": "unit test for the empty case" }],
    "risks": ["callers that send an empty value"]
  }
}
```

## Routing

| Result | Goes to |
|---|---|
| P1 to P3 as expected and the plan approved | 02 implement |
| P1 = NO | Back to the worker with the finding |
| Plan rejected at the gate | 05 close with the reason |

## Agents

| Question | Who gathers the state | Source | Who answers |
|---|---|---|---|
| P1, P2, P3 | explorer (clean context) | The plan and the code it names | the main session |
