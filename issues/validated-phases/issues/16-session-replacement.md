---
id: 1fd1dae5-6600-462c-9af0-8879cb902729
title: "Session replacement and cleanup"
type: issue
status: done
blocked_by:
  - 15-session-readiness.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

shelli create --replace-stopped archives a stopped session and creates a new instance with the same name. It refuses to replace a running session. stop and kill can require the instance id.

## Acceptance criteria

- [x] A stopped session can be replaced
- [x] A running session cannot be replaced
- [x] The archived transcript is kept

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
