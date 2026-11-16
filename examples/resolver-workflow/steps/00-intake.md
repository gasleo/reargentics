# 00 · Intake

Understand what is being asked and decide which steps apply. Applies to every ticket.

## Questions

| Id | Question | Values | Type | Expected / effect |
|---|---|---|---|---|
| Q1 | What kind of change is this? | BUG · FEATURE | Routing | Decides the route; no conservative value |
| Q2 | Is there enough detail to start (steps to reproduce for a bug, acceptance criteria for a feature)? | YES · NO · UNKNOWN | Verification | YES. NO ends the run with the questions to ask |
| Q3 | Does the change touch code? | YES · NO · UNKNOWN | Routing, conservative YES | YES activates 01 to 04 |

## Order

Q1 and Q2 first: they only need the ticket. Then Q3. If Q2 is NO, nothing else runs: ask the user and stop.

The scope gate (`scope`) asks the user to confirm the repositories and the branch each one starts from, in one batch.

## Output contract

```json
{
  "step": "00-intake",
  "ticket": "ABC-123",
  "answers": {
    "Q1": { "value": "BUG", "confidence": 0.92 },
    "Q2": { "value": "YES", "confidence": 0.88 },
    "Q3": { "value": "YES", "confidence": 0.9 }
  },
  "global_confidence": 0.73,
  "added_steps": [],
  "artifact": {
    "kind": "bug",
    "repos": [{ "name": "service-a", "local": "~/work/service-a", "branch": "main" }],
    "steps": ["01", "02", "03", "04", "05"]
  }
}
```

## Routing

| Result | Goes to |
|---|---|
| Q2 = NO | Questions to the user, then stop |
| Q3 = NO | 05 close |
| Otherwise | 01 plan |

## Agents

| Question | Who gathers the state | Source | Who answers |
|---|---|---|---|
| Q1, Q2 | researcher | The ticket and its comments | the main session |
| Q3 | explorer | What the ticket asks against the code | the main session |
