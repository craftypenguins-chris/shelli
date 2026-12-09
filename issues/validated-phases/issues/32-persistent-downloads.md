---
id: 4d2c1615-7848-41c6-a3f2-1934195271b9
title: "Persistent downloads"
type: issue
status: done
blocked_by:
  - 31-multi-packet-uploads.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

An armored download uses one helper for every read range and the final checksum. The result is published locally only when the checksum matches.

## Acceptance criteria

- [x] A 1 MiB download matches the remote checksum
- [x] A file that changes during the download is not published

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
