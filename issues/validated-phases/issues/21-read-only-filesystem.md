---
id: 3da62697-6577-48d1-a689-284e029accb5
title: "Read-only remote filesystem"
type: issue
status: done
blocked_by:
  - 20-operation-policies.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

shelli fs stat, ls, read, checksum, and download read files through the guarded session. Download checks the checksum and will not overwrite a local file.

## Acceptance criteria

- [x] Binary files and unusual names round-trip
- [x] A file that changes during download is not published

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
