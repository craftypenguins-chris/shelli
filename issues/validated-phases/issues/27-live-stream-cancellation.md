---
id: c8624999-3446-4a37-a4d5-b244283188bd
title: "Live stream cancellation"
type: issue
status: done
blocked_by:
  - 26-failure-containment.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

shelli machine stream-status and stream-cancel report and stop an in-flight transfer. Cancel is tied to the operation id and context generation.

## Acceptance criteria

- [x] Cancel stops the named transfer
- [x] A cancel for a finished operation is rejected

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
