---
id: e0439bd5-d487-4e44-9a5a-aa719e33fcbb
title: "Session readiness and connection loss"
type: issue
status: done
blocked_by:
  - 14-private-machine-receive.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

shelli context --wait-ready --bind waits for the ready prompt and binds that session instance. If the terminal closes, the session is quarantined and an unfinished task is marked unknown instead of replayed.

## Acceptance criteria

- [x] Binding can wait for the prompt
- [x] A late prompt after the deadline is rejected
- [x] A dropped connection does not rerun the command

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
