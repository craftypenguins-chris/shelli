---
id: f00d925d-870f-469a-a3dc-e286bd670893
title: "Detached tasks"
type: issue
status: done
blocked_by:
  - 10-incremental-frame-parsing.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

shelli exec --shell --detach starts a command the daemon owns. shelli task status, output, and wait report the result, including the remote exit code, after the original command has returned.

## Acceptance criteria

- [x] A task keeps running after the starting command exits
- [x] Two sessions can run tasks at the same time
- [x] A daemon restart keeps the task record and does not run the command again

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
