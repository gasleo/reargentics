# Contract: extensions to the base contract

Every step ends in a JSON contract with the base fields of the resolver (`step`, `ticket`, `answers`, `entities`, `deviations`, `low_confidence`, `global_confidence`, `evidence`, `gates`, `actions`, `added_steps`, `artifact`). This package adds nothing to them: what is specific to a step goes in its `artifact`.

## Answers

Each question of a step note has an id (`Q1`, `Q2`, …) and a closed set of values. In `answers.<id>`:

- `value`: one of the values the question declares.
- `origin`: `deterministic` (a command or a check decided it), `classified` (you decided it, with a `confidence` between 0 and 1), `user` (the user answered; no confidence) or `derived` (taken from another answer, with `derived_from`).
- `resolved: "conservative"`: a routing question under its threshold, settled to the value that skips no control.

## Actions

Everything that leaves the machine (push, pull request, a comment on the tracker) is an entry in `actions` with one of `pending-ok`, `pending-user`, `ok`, `done`, `discarded`. Nothing moves from `pending-ok` to `done` without an explicit approval for that action. An action is closed in the contract where it was born.

## Artifact by step

| Step | `artifact` |
|---|---|
| 00-intake | `kind` (`bug` or `feature`), `repos` (name, local path, branch), `steps` (ids that apply) |
| 01-plan | `plan` (list of changes), `risks` |
| 02-implement | `commits` (hash, subject), `tests` (command, result) |
| 03-review | `findings` (id, severity, status) |
| 04-pull-request | `pr` (title, body, url once opened) |
| 05-close | `summary`, `follow_ups` |
