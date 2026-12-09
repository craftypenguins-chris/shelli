---
id: 5ce9247e-ff6a-4c00-9b56-3ce61668f2c0
title: "Armored filesystem reads"
type: issue
status: done
blocked_by:
  - 27-live-stream-cancellation.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

fs stat, ls, read, checksum, and download can use --backend armored-pty-v2. The filesystem request travels in the armored protocol. inline-gnu remains the default.

## Acceptance criteria

- [x] The same metadata is returned by both backends
- [x] A path of the maximum length still works

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
