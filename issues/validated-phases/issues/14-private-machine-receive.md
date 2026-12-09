---
id: a31090ff-b7da-412d-8c50-fbc659acb07c
title: "Private machine receive protocol"
type: issue
status: done
blocked_by:
  - 13-task-cancellation-and-input.md
parent: issues/validated-phases/spec.md
date: 2026-12-09
labels: []
---

## What was built

shelli machine probe receives binary data through the guarded session. The payload is checked with SHA-256 and is not written into the normal terminal history.

## Acceptance criteria

- [x] An empty payload and a 64 KiB payload round-trip
- [x] A malformed payload is rejected
- [x] A timed-out transfer does not leak into later history

## Comments

Recorded after the fact. This phase was already validated on the feature/agent-execution branch.
