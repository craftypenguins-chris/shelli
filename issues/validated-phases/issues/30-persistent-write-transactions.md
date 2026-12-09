---
id: 8460b82f-09b2-4ab6-abbb-710126a8d471
title: "Persistent write transactions"
type: issue
status: done
blocked_by:
  - 29-armored-filesystem-writes.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

One armored helper handles stage, append, commit, and cleanup for a single write. The grant is checked again before each mutation.

## Acceptance criteria

- [x] A write uses one helper for the whole transaction
- [x] A grant revoked before commit does not publish

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
