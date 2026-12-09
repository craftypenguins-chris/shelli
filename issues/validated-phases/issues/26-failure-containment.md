---
id: 685acb24-d269-4d1b-94d3-e57636b523ce
title: "Transport failure containment"
type: issue
status: done
blocked_by:
  - 25-armored-streaming.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

If the helper's worker dies, a foreground gate keeps the pending bytes from reaching the shell. The session is quarantined instead of being reused.

## Acceptance criteria

- [x] Killing the worker does not execute the leftover input in Bash

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
