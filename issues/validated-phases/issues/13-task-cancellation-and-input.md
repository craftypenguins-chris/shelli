---
id: add9d519-3abb-4f88-a8f9-1a43c277df49
title: "Task cancellation and controlled input"
type: issue
status: done
blocked_by:
  - 12-live-task-streaming.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

shelli task cancel sends an interrupt to that task and checks that the original shell returned. shelli task input answers a cooperative prompt and rejects a stale sequence number.

## Acceptance criteria

- [x] Cancel applies only to the named task
- [x] A failed interrupt quarantines the session
- [x] Input after the prompt sequence has moved is rejected

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
