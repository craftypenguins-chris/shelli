---
id: 3892d5a6-8f0c-40c6-9fbe-10229880b743
title: "Patch remote files"
type: issue
status: done
blocked_by:
  - 03-safer-writes.md
parent: issues/remote-files/spec.md
date: 2026-12-09
labels: []
---

## What to build

An agent can apply a diff to a remote file only when the file is still the version that was read. The result is checked the same way as any other write.

## Acceptance criteria

- [ ] A matching diff updates the file and returns the new version
- [ ] A diff against a changed file is refused and the file is unchanged
- [ ] Tests use a disposable directory

## Comments

`shelli fs patch` reads the remote file, refuses the diff when `--expect-version` is not the current version, and publishes a matching diff through the existing replacement write. A mismatched hunk is refused before any write. The session test uses a disposable directory. Daemon package tests for the diff and the version check passed.
