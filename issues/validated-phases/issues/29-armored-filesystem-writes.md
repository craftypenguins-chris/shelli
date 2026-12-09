---
id: ddc3d6bd-3f6c-4616-a3c0-cfe47745cc32
title: "Armored filesystem writes"
type: issue
status: done
blocked_by:
  - 28-armored-filesystem-reads.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

fs write --backend armored-pty-v2 uses the armored transport for create and replace, with the same grant and version checks as the inline backend.

## Acceptance criteria

- [x] Create and replace work through the armored backend
- [x] Revoking the grant after staging does not publish the file

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
