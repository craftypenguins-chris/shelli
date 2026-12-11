---
id: 839ac8af-f4ea-431a-8866-bd0f1edec878
title: "Terminal safety and bounded history"
type: issue
status: done
blocked_by:
  - 18-daemon-diagnostics.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

Normal text output escapes terminal control sequences. File-backed history is compacted to a bounded size, and readers are told when bytes were dropped. Replacing a session does not delete archives just to make room.

## Acceptance criteria

- [x] Raw output remains available with --raw
- [x] History compaction keeps the newest portion
- [x] An archive over the budget refuses replacement instead of deleting archives

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
