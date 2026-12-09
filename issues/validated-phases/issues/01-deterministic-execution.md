---
id: 5351c7c9-dccf-425c-be61-95a38b74e1eb
title: "Deterministic command execution"
type: issue
status: done
blocked_by: []
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

shelli exec --shell runs a command in a persistent Bash session and returns when that command finishes. Completion comes from a unique marker and the remote exit code, not from a pause in terminal output.

## Acceptance criteria

- [x] Persistent working directory, environment, and shell functions
- [x] Remote exit codes 1 and 42 propagate to the local process
- [x] A command that is silent for several seconds still waits for completion

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
