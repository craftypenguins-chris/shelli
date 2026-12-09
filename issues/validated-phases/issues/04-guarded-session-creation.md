---
id: fc5a63d4-d045-46f7-aaa1-30514eb49fb0
title: "Guarded session creation"
type: issue
status: done
blocked_by:
  - 03-daemon-lifecycle.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

shelli create --guarded waits for a daemon-chosen Bash prompt and will not bind until the expected host and user are present. The placeholder @SHELLI_BASH@ supplies that prompt.

## Acceptance criteria

- [x] A session can be created for a local shell and for Teleport
- [x] Binding waits until the ready prompt is visible
- [x] Commands are not sent into a login prompt

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
