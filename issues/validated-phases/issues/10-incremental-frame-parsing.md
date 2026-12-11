---
id: 6e9d30f4-1f81-4b7c-addd-30603054c4dd
title: "Incremental frame parsing and atomic cursors"
type: issue
status: done
blocked_by:
  - 09-privilege-expiry-and-recovery.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

Command completion is parsed from the output stream as it arrives. Each reader has its own cursor, and advancing a cursor does not repeat output another reader already consumed.

## Acceptance criteria

- [x] Markers split across reads still complete
- [x] Concurrent readers do not see each other's consumed output

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
