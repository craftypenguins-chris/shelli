---
id: 4e086a79-5c50-41bf-bea3-fc16865b8fe6
title: "Operation policies and auditing"
type: issue
status: done
blocked_by:
  - 19-terminal-safety-and-history.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

daemon.json can limit sessions, concurrent operations, timeouts, privilege lifetime, and context depth. New work can require a successful audit write. The audit log rotates and does not store command text or tokens.

## Acceptance criteria

- [x] A command over the configured timeout is refused
- [x] Audit rotation keeps the current file and one previous file
- [x] A failed required audit blocks new work

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
