---
id: cd931741-2096-4401-bdb1-c3ab91d06e3b
title: "Private daemon access controls"
type: issue
status: done
blocked_by:
  - 05-automatic-context-enforcement.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

The daemon accepts only the owning local user. Its runtime directory is mode 0700, its socket is mode 0600, and on Linux it checks the peer uid.

## Acceptance criteria

- [x] An insecure existing runtime directory is rejected
- [x] Session history and metadata stay private
- [x] Another local uid is not treated as the owner

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
