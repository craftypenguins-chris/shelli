---
id: 2b7cc09c-6922-4ccc-8929-3a88cca79dee
title: "Daemon lifecycle controls"
type: issue
status: done
blocked_by:
  - 02-context-guardrails.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

shelli daemon status, start, stop, and restart manage the per-user daemon. Stop and restart refuse to drop active sessions unless --force is set.

## Acceptance criteria

- [x] Status reports the daemon pid and session counts
- [x] A second start does not replace a running daemon
- [x] Active sessions block stop and restart without --force

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
