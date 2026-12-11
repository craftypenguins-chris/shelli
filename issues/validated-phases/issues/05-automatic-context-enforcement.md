---
id: 00cf4168-9a0c-4a12-a7b1-a04e21c69206
title: "Automatic context enforcement"
type: issue
status: done
blocked_by:
  - 04-guarded-session-creation.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

After context --bind, the daemon stores the context token and applies it to later exec --shell commands. The caller does not have to pass the token each time.

## Acceptance criteria

- [x] Bound commands run only in the stored context
- [x] Two sessions to the same host keep separate tokens
- [x] A context failure quarantines that session only

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
