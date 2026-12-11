---
id: bb1e6603-ef55-4279-a0c7-eb9bd34e55f4
title: "Safer remote writes"
type: issue
status: done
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

Replacement now copies the existing file's owner, group, and permission bits onto the published file before the directory entry is swapped. A stale version or checksum still returns CONFLICT and leaves the destination bytes and metadata unchanged. The helper test uses a disposable directory and a mode 0640 file. Daemon package tests passed. Create is still mode 0600. An empty armored file publishes, and its chunk list is an empty list rather than omitted. Hard links and extended attributes are still refused.
