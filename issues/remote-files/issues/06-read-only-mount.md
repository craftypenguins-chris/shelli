---
id: ebf49642-e99c-47d2-a92b-74fde0ef52d5
title: "Read-only remote mount"
type: issue
status: done
blocked_by:
  - 04-patch-files.md
parent: issues/remote-files/spec.md
date: 2026-12-09
labels: []
---

## What to build

A prototype mount exposes one remote directory as local files, read only, pinned to one execution context. If that context changes or the session drops, the mount stops serving files. It must not fall through to the parent filesystem.

## Acceptance criteria

- [ ] Reads through the mount match the remote directory for the pinned context
- [ ] After the context changes, the mount no longer serves those files
- [ ] The mount is read only

## Comments

`shelli mount` serves one remote directory through Linux FUSE, read only, pinned to the session instance, generation, and context token. Reads use the existing inline filesystem API. When the context changes, later reads fail and the mount stays in place, so the directory underneath is not exposed. A disposable-directory test covered a matching read, a rejected write, and a failed read after entering another shell.
