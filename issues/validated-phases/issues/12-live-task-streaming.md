---
id: b0c80af3-2ae1-48be-97e8-8843554caeeb
title: "Live task streaming"
type: issue
status: done
blocked_by:
  - 11-detached-tasks.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

shelli task output --follow and exec --shell --follow show output while a task runs. Stopping the follower does not cancel the task. The retained output is the latest portion, and a slow reader is told when bytes were dropped.

## Acceptance criteria

- [x] Two followers can read the same task
- [x] Interrupting a follower leaves the task running
- [x] Evicted bytes are reported

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
