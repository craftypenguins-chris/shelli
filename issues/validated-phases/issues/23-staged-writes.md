---
id: 0dd2c49b-ef0d-4bfb-87de-32fb0b01af31
title: "Staged remote writes"
type: issue
status: done
blocked_by:
  - 22-write-grants.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

shelli fs write uploads to a private temporary file, checks the checksum, and publishes with a no-overwrite create or a version-checked replace.

## Acceptance criteria

- [x] Create does not overwrite an existing file
- [x] A stale version is rejected
- [x] A failed publish leaves the destination unchanged

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
