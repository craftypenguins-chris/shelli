---
id: a2aaf9b2-d832-4acd-bc52-aeb2391c3514
title: "Filesystem write grants"
type: issue
status: done
blocked_by:
  - 21-read-only-filesystem.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

Filesystem writes are off until daemon policy allows them and the session has shelli fs grant-write for the current context. Entering sudo or a container clears the grant.

## Acceptance criteria

- [x] A write without a grant is refused
- [x] A grant does not survive a context change

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
