---
id: 1d345982-f62d-4e03-a0b8-72acf1e6b00e
title: "Privilege expiry and recovery"
type: issue
status: done
blocked_by:
  - 08-context-reporting.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

sudo and Docker contexts expire by lifetime and by idle time. New commands are refused after expiry. Recovery requires context --recover with the saved parent token. Privilege transitions are written to the security audit log without command text or tokens.

## Acceptance criteria

- [x] An expired context denies execution and does not switch context by itself
- [x] leave still returns to the verified parent
- [x] A saved parent can be recovered explicitly

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
