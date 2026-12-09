---
id: bb1e6603-ef55-4279-a0c7-eb9bd34e55f4
title: "Safer remote writes"
type: issue
status: ready-for-agent
blocked_by:
  - 02-measure-transfers.md
parent: issues/remote-files/spec.md
date: 2026-12-09
labels: []
---

## What to build

A write keeps the file's ownership and permissions. If the file changed after it was read, the write is refused and the previous file is left in place.

## Acceptance criteria

- [ ] Replacing a file keeps its owner, group, and mode
- [ ] A write that names a stale version does not change the destination
- [ ] Tests use a disposable directory, not a system configuration file

## Comments
